package daemon_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func fakeAgyScript(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.That(t, ok, "caller path")
	p := filepath.Join(filepath.Dir(file), "..", "..", "tests", "fake_agy_acp.py")
	_, err := os.Stat(p)
	require.NoError(t, err)
	return p
}

func startAgyFixture(t *testing.T, stateDir, root, cwd string, extra ...daemon.BackendConfig) (fixture, func()) {
	t.Helper()
	backends := append([]daemon.BackendConfig{{
		ID:      "agy",
		Driver:  "agy",
		Name:    "Antigravity CLI",
		Enabled: true,
		Bin:     fakeAgyScript(t),
		Root:    root,
	}}, extra...)
	f, srv := fixture{}.listen(t, daemon.Config{
		Token:          "secret",
		StateDir:       stateDir,
		Cwd:            cwd,
		DefaultBackend: "agy",
		BackendConfigs: backends,
		NoPlanUsage:    true,
	})
	closed := false
	stop := func() {
		if !closed {
			closed = true
			_ = f.s.Close()
			srv.Close()
		}
	}
	t.Cleanup(stop)
	return f, stop
}

func waitOpState(t *testing.T, c *wire, opID string, want func(proto.OperationStatus) bool) proto.OperationStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last proto.OperationStatus
	for time.Now().Before(deadline) {
		last = callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: opID})
		if want(last) {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("operation %s did not reach expected state; last=%+v", opID, last)
	return last
}

func findRoute(t *testing.T, routes []proto.ModelRoute, backendID, modelID string) proto.ModelRoute {
	t.Helper()
	for _, r := range routes {
		if r.BackendID == backendID && r.Model == modelID {
			return r
		}
	}
	t.Fatalf("route (%s, %s) not found in %+v", backendID, modelID, routes)
	return proto.ModelRoute{}
}

func TestAgyWireLifecycleStreamingToolsAndPermissions(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))

	f, _ := startAgyFixture(t, stateDir, root, cwd)
	c := f.connect(t)

	// 1. Cold models preview returns AGY models without creating native sessions.
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	flash := findRoute(t, pv.Routes, "agy", "gemini-4-flash")
	require.That(t, slices.Equal(neon.Thinking, []string{"low", "medium", "high", "xhigh"}), neon)
	require.That(t, slices.Equal(flash.Thinking, []string{"low", "high"}), flash)
	require.That(t, !neon.Images, neon)
	_, statErr := os.Stat(filepath.Join(root, "conversations"))
	require.That(t, os.IsNotExist(statErr), "models.preview must stay cold")

	// 2. Create a new AGY session.
	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "agy-create-1",
		Cwd:        cwd,
		RouteID:    neon.RouteID,
		Thinking:   "high",
	})
	h := opened.Session.Session
	require.That(t, opened.Session.Phase == proto.PhaseLive && opened.Session.Source == "agy", opened.Session)
	c.snapshot(h)

	// 3. Streaming turn: thinking + text + usage + fallback title + SQLite settlement.
	op1 := callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-1", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "stream",
	})
	require.That(t, op1.State == "send_attempting", op1)
	st1 := waitOpState(t, c, "agy-op-1", func(s proto.OperationStatus) bool { return s.State == "completed" })
	require.That(t, st1.State == "completed", st1)
	snap := c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		if s.Meta.Busy {
			return false
		}
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "hello world!" && it.Thinking == "thinking-step" {
				return true
			}
		}
		return false
	})
	require.That(t, snap.Meta.Name == "Streamed Title", snap.Meta)

	// 4. Tool call turn + SQLite tool item projection (must also preserve Turn 2 user message).
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-2", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "tool:run_command",
	})
	waitOpState(t, c, "agy-op-2", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var sawUser, sawTool, sawReply bool
		for _, it := range s.Items {
			if it.Role == "user" && it.Text == "tool:run_command" {
				sawUser = true
			}
			if it.Role == "tool" && it.ToolName == "run_command" && it.HasResult && strings.Contains(it.Text, "tool-output-ok") {
				sawTool = true
			}
			if it.Role == "assistant" && it.Text == "done-tool:run_command" {
				sawReply = true
			}
		}
		return !s.Meta.Busy && sawUser && sawTool && sawReply
	})

	// 5. Switch model + thinking level to gemini-4-flash / low (must also preserve Turn 3 user message).
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-3", RouteID: flash.RouteID, Thinking: "low", Intent: "next", Text: "switched",
	})
	waitOpState(t, c, "agy-op-3", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var sawUser, sawReply bool
		for _, it := range s.Items {
			if it.Role == "user" && it.Text == "switched" {
				sawUser = true
			}
			if it.Role == "assistant" && it.Text == "reply:gemini-4-flash:low:switched" {
				sawReply = true
			}
		}
		return !s.Meta.Busy && sawUser && sawReply
	})

	// A sanitized prompt in native history must still cover its own preview.
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-normalized", RouteID: flash.RouteID, Thinking: "low", Intent: "next", Text: "line\r\nbreak",
	})
	waitOpState(t, c, "agy-normalized", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var prompts, answers int
		for _, it := range s.Items {
			if it.Text == "line\nbreak" {
				prompts++
			}
			if it.Text == "reply:gemini-4-flash:low:line\nbreak" {
				answers++
			}
		}
		return !s.Meta.Busy && prompts == 1 && answers == 1
	})

	// 6. Safe one-time permission approval (allow_always stripped, offers TrustDirectory, manual by default).
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-4", RouteID: flash.RouteID, Thinking: "low", Intent: "next", Text: "perm:run_command",
	})
	dlg := c.singleRouteDialog(h, 3*time.Second)
	require.That(t, dlg.Method == "select" && dlg.TrustDirectory == cwd, dlg)
	require.That(t, slices.Equal(dlg.Options, []string{"Allow once", "Reject once"}), dlg.Options)
	choice := "Allow once"
	epoch := dlg.BindingEpoch
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dlg.ID, BindingEpoch: &epoch, Value: &choice,
	}, nil)
	waitOpState(t, c, "agy-op-4", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "perm-result:selected:opt-allow-once" {
				return !s.Meta.Busy
			}
		}
		return false
	})

	// 7. Unsupported v1 capabilities must be rejected explicitly.
	errSteer := c.wait(c.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-bad-steer", RouteID: flash.RouteID, Thinking: "low", Intent: "steer", Text: "nope",
	}), nil)
	require.That(t, errSteer != nil, "steer must be rejected")

	errImg := c.wait(c.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-bad-img", RouteID: flash.RouteID, Thinking: "low", Intent: "next", Text: "nope",
		Images: []view.Image{{MimeType: "image/png", Data: "iVBORw0KGgo="}},
	}), nil)
	require.That(t, errImg != nil, "images must be rejected")

	errCompact := c.wait(c.send(proto.MethodSessionCompact, proto.CompactParams{Session: h}), nil)
	require.That(t, errCompact != nil, "compact must be rejected")
}

func TestAgyWireQueueAbortCrashAndColdReopen(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))

	f1, stop1 := startAgyFixture(t, stateDir, root, cwd)
	c1 := f1.connect(t)

	pv := callResult[proto.ModelsPreviewResult](c1, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")

	opened := callResult[proto.SessionOpened](c1, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "agy-create-q", Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h := opened.Session.Session
	logicalID := opened.Session.LogicalID
	c1.snapshot(h)

	// 1. Daemon FIFO queueing: hold turn 1 while queueing turn 2, release gate -> both complete in order.
	// Keep the first input short regardless of the test directory's length.
	const gate1 = "gate1"
	op1 := callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "q-op-1", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "hold:" + gate1,
	})
	require.That(t, op1.State == "send_attempting", op1)

	op2 := callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "q-op-2", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "queued-second",
	})
	require.That(t, op2.State == "queued", op2)

	require.NoError(t, os.WriteFile(filepath.Join(cwd, gate1), []byte("go"), 0o600))
	waitOpState(t, c1, "q-op-1", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitOpState(t, c1, "q-op-2", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c1.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		if s.Meta.Busy || len(s.Items) != 4 || s.Meta.MessageCount != 4 {
			return false
		}
		return s.Items[3].Role == "assistant" && s.Items[3].Text == "reply:gemini-4-neon:high:queued-second"
	})

	// 2. Active abort via session.abort.
	gate2 := filepath.Join(base, "gate2")
	callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "q-op-abort", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "hold:" + gate2,
	})
	snapBusy := c1.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy })
	epoch := snapBusy.Meta.BindingEpoch
	c1.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &epoch}, nil)
	stAbort := waitOpState(t, c1, "q-op-abort", func(s proto.OperationStatus) bool { return s.State == "failed" })
	require.That(t, stAbort.Reason == "interrupted", stAbort)

	// 3. Shutdown Server #1 and start Server #2 -> cold discovery, cold history read, then live resume!
	_ = c1.c.CloseNow()
	stop1()

	trace := filepath.Join(base, "cold-trace")
	t.Setenv("FAKE_AGY_TRACE_FILE", trace)
	f2, _ := startAgyFixture(t, stateDir, root, cwd)
	c2 := f2.connect(t)

	// The native preview now describes a later turn. Both idle lists must
	// show the same first input as the opened session without starting a writer.
	query := proto.SessionsListParams{Indexed: true, LogicalIDs: []string{logicalID}}
	page := callResult[proto.SessionsListResult](c2, proto.MethodSessionsList, query)
	require.That(t, page.TitlesPending, page)
	for page.TitlesPending {
		for !hasEvent(c2.events, proto.EventSessionsChanged) {
			c2.read()
		}
		c2.events = nil
		page = callResult[proto.SessionsListResult](c2, proto.MethodSessionsList, query)
	}
	require.That(t, len(page.Sessions) == 1 && page.Sessions[0].Session == "" && page.Sessions[0].Name == "" && page.Sessions[0].FirstMessage == "hold:"+gate1, page)
	_, err := os.Stat(trace)
	require.That(t, os.IsNotExist(err), "title hydration launched a writer", err)

	list := callResult[proto.SessionsListResult](c2, proto.MethodSessionsList, proto.SessionsListParams{})
	var found bool
	for _, s := range list.Sessions {
		if s.LogicalID == logicalID {
			found = true
			require.That(t, s.Source == "agy" && s.Session == "" && s.Name == "" && s.FirstMessage == page.Sessions[0].FirstMessage, s)
		}
	}
	require.That(t, found, list.Sessions)

	reopened := callResult[proto.SessionOpened](c2, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	require.That(t, reopened.Session.Phase == proto.PhaseCold, reopened.Session)
	h2 := reopened.Session.Session
	snapCold := c2.snapshot(h2)
	require.That(t, snapCold.Meta.Title == page.Sessions[0].FirstMessage, snapCold.Meta.Title, page.Sessions[0])
	var hasPrior bool
	for _, it := range snapCold.Items {
		if it.Role == "assistant" && it.Text == "reply:gemini-4-neon:high:queued-second" {
			hasPrior = true
		}
	}
	require.That(t, hasPrior, snapCold.Items)

	// Submit on cold reopened session -> resumes exact native session and appends new turn.
	pv2 := callResult[proto.ModelsPreviewResult](c2, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon2 := findRoute(t, pv2.Routes, "agy", "gemini-4-neon")
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h2, OperationID: "q-op-resumed", RouteID: neon2.RouteID, Thinking: "high", Intent: "next", Text: "after-reopen",
	})
	waitOpState(t, c2, "q-op-resumed", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c2.until(h2, 3*time.Second, func(s proto.Snapshot) bool {
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "reply:gemini-4-neon:high:after-reopen" {
				return !s.Meta.Busy
			}
		}
		return false
	})

	// 4. Mid-turn crash -> operation becomes unknown (never auto-resent).
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h2, OperationID: "q-op-crash", RouteID: neon2.RouteID, Thinking: "high", Intent: "next", Text: "crash",
	})
	stCrash := waitOpState(t, c2, "q-op-crash", func(s proto.OperationStatus) bool { return s.State == "unknown" })
	require.That(t, stCrash.State == "unknown", stCrash)
}

func TestAgyWireEOFAndBrokenDBDoNotCorruptSettledOutcome(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))

	f, _ := startAgyFixture(t, stateDir, root, cwd)
	c := f.connect(t)
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")

	// 1. Subprocess exits immediately after sending end_turn: EOF must NOT
	// overwrite the settled completed outcome with unknown/writer_closed.
	opened1 := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "agy-eof-1", Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h1 := opened1.Session.Session
	c.snapshot(h1)
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h1, OperationID: "op-eof-after-reply", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "exit-after-reply",
	})
	st1 := waitOpState(t, c, "op-eof-after-reply", func(s proto.OperationStatus) bool {
		return s.State == "completed" || s.State == "unknown" || s.State == "failed"
	})
	require.That(t, st1.State == "completed", st1)

	// 2. Native SQLite DB corrupted right before end_turn: settlement must still
	// succeed independently of history refresh.
	opened2 := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "agy-corrupt-1", Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h2 := opened2.Session.Session
	c.snapshot(h2)
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h2, OperationID: "op-broken-db", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "corrupt-db-after-reply",
	})
	st2 := waitOpState(t, c, "op-broken-db", func(s proto.OperationStatus) bool {
		return s.State == "completed" || s.State == "unknown" || s.State == "failed"
	})
	require.That(t, st2.State == "completed", st2)
}

func TestAgyWireMultiBackendIsolationAndDoctor(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	agyRoot := filepath.Join(base, ".gemini", "antigravity-cli")
	piRoot := filepath.Join(base, "pi-agent")
	cwd := filepath.Join(base, "work")
	for _, p := range []string{cwd, piRoot} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	writeTransferModels(t, piRoot, 65536)

	piBin := fixtureScript(t, "testdata/handoff_pi.py")
	f, _ := startAgyFixture(t, stateDir, agyRoot, cwd, daemon.BackendConfig{
		ID:      "pi",
		Driver:  "pi",
		Name:    "Pi",
		Enabled: true,
		Bin:     piBin,
		Root:    piRoot,
	})
	c := f.connect(t)

	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	agyRoute := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	var piRoute proto.ModelRoute
	for _, r := range pv.Routes {
		if r.BackendID == "pi" {
			piRoute = r
			break
		}
	}
	require.That(t, piRoute.RouteID != "", pv.Routes)

	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "iso-create", Cwd: cwd, RouteID: agyRoute.RouteID, Thinking: "high",
	})
	h := opened.Session.Session
	c.snapshot(h)
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "iso-op-1", RouteID: agyRoute.RouteID, Thinking: "high", Intent: "next", Text: "hello-iso",
	})
	waitOpState(t, c, "iso-op-1", func(s proto.OperationStatus) bool { return s.State == "completed" })

	// Cross-backend submit to AGY session using Pi route must be rejected with handoff_required.
	errCross := c.wait(c.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "iso-cross", RouteID: piRoute.RouteID, Intent: "next", Text: "cross",
	}), nil)
	require.That(t, errCross != nil && strings.Contains(errCross.Error(), proto.HandoffRequired), errCross)

	// Read-only handoff from AGY to Pi prepares sanitized Markdown draft without mutating source.
	handoff := callResult[proto.SessionHandoffResult](c, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session: h, TargetBackend: "pi",
	})
	require.That(t, strings.Contains(handoff.Text, "hello-iso") && strings.Contains(handoff.Text, "reply:gemini-4-neon:high:hello-iso"), handoff.Text)

	// CheckBackends reports healthy CLI root and rejects Desktop store root.
	desktopRoot := filepath.Join(base, ".gemini", "antigravity")
	_, checks, err := daemon.CheckBackends(daemon.FileConfig{
		DefaultBackend: "agy",
		Backends: []daemon.BackendConfig{
			{ID: "agy", Driver: "agy", Enabled: true, Bin: fakeAgyScript(t), Root: agyRoot},
			{ID: "agy-desk", Driver: "agy", Enabled: true, Bin: fakeAgyScript(t), Root: desktopRoot},
		},
	})
	require.NoError(t, err)
	require.That(t, len(checks) == 2, checks)
	require.That(t, checks[0].ID == "agy" && checks[0].Available, checks[0])
	require.That(t, checks[1].ID == "agy-desk" && !checks[1].Available && strings.Contains(checks[1].Reason, "desktop"), checks[1])
}
