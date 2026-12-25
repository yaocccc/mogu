package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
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

func TestAgyDirectoryTrustWire(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	child := filepath.Join(cwd, "child")
	traceFile := filepath.Join(base, "agy-trust-trace.jsonl")
	for _, p := range []string{stateDir, cwd, child} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	t.Setenv("FAKE_AGY_TRACE_FILE", traceFile)
	cfgPath := filepath.Join(stateDir, proto.DaemonConfigFile)

	f1, stop1 := startAgyFixture(t, stateDir, root, cwd)
	c := f1.connect(t)

	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	flash := findRoute(t, pv.Routes, "agy", "gemini-4-flash")
	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "agy-trust-1", Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h := opened.Session.Session
	logicalID := opened.Session.LogicalID
	c.snapshot(h)

	waitAssistant := func(w *wire, sess, text string) {
		t.Helper()
		w.until(sess, 5*time.Second, func(s proto.Snapshot) bool {
			if s.Meta.Busy {
				return false
			}
			for _, it := range s.Items {
				if it.Role == "assistant" && it.Text == text {
					return true
				}
			}
			return false
		})
	}
	countAssistant := func(w *wire, sess, text string) int {
		t.Helper()
		snap := w.snapshot(sess)
		n := 0
		for _, it := range snap.Items {
			if it.Role == "assistant" && it.Text == text {
				n++
			}
		}
		return n
	}

	// 1. Default manual approval: selecting "Allow once" does NOT persist trust,
	// so the second permission in the same turn still prompts manually.
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "trust-op-manual", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "perm-seq:2",
	})
	d1 := c.singleRouteDialog(h, 3*time.Second)
	require.That(t, d1.Method == "select" && d1.TrustDirectory == cwd, d1)
	require.That(t, slices.Equal(d1.Options, []string{"Allow once", "Reject once"}), d1.Options)

	// Invalid / forged trust responses must be rejected without consuming d1.
	allowOnce := "Allow once"
	wrongEpoch := d1.BindingEpoch + 1
	c.fails(proto.CodeUnavailable, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &wrongEpoch, TrustDirectory: true,
	})
	for _, bad := range []proto.DialogResponse{
		{Value: &allowOnce, TrustDirectory: true},
		{Cancelled: true, TrustDirectory: true},
	} {
		bad.Session, bad.Dialog, bad.BindingEpoch = h, d1.ID, &d1.BindingEpoch
		c.fails(proto.CodeBadRequest, proto.MethodSessionDialog, bad)
	}
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch, Value: &allowOnce,
	}, nil)

	// Second permission still prompts manually; now explicitly grant AGY directory trust.
	d2 := c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].ID != d1.ID
	}).Meta.Dialogs[0]
	require.That(t, d2.Method == "select" && d2.TrustDirectory == cwd, d2)
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d2.ID, BindingEpoch: &d2.BindingEpoch, TrustDirectory: true,
	}, nil)
	waitOpState(t, c, "trust-op-manual", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c, h, "perm-seq-result:selected:opt-allow-once,selected:opt-allow-once")

	// Verify mogud.json persisted exact cwd ONLY under backendTrust.agy,
	// leaving top-level trustAll and trustedDirectories untouched.
	savedCfg, err := daemon.LoadConfig(stateDir)
	require.NoError(t, err)
	require.That(t, !savedCfg.TrustAll && len(savedCfg.TrustedDirectories) == 0, savedCfg)
	require.That(t, !savedCfg.BackendTrust["agy"].TrustAll && slices.Equal(savedCfg.BackendTrust["agy"].TrustedDirectories, []string{cwd}), savedCfg.BackendTrust)

	// 2. Subsequent multi-permission turn auto-approves strictly with opt-allow-once.
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "trust-op-auto-seq", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "perm-seq:3",
	})
	waitOpState(t, c, "trust-op-auto-seq", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c, h, "perm-seq-result:selected:opt-allow-once,selected:opt-allow-once,selected:opt-allow-once")

	// 3. Ambiguous multi-allow_once permission must NOT be auto-approved even when
	// cwd is trusted, must NOT offer TrustDirectory, and must reject TrustDirectory:true.
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "trust-op-multi", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "perm-multi-allow",
	})
	dm := c.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm.Method == "select" && dm.TrustDirectory == "", dm)
	c.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm.ID, BindingEpoch: &dm.BindingEpoch, TrustDirectory: true,
	})
	pickSandbox := "Allow once (sandbox)"
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm.ID, BindingEpoch: &dm.BindingEpoch, Value: &pickSandbox,
	}, nil)
	waitOpState(t, c, "trust-op-multi", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c, h, "perm-result:selected:opt-allow-sandbox")

	// 4. Lifecycle gates under active directory trust:
	// 4a. Permission arriving during set_config_option (before session/prompt write)
	// must be cancelled at source rather than auto-approved! Open a fresh writer
	// after setting the env var so the spawned fake ACP child sees it.
	t.Setenv("FAKE_AGY_PERM_DURING_SET_CONFIG", "1")
	preOpened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "agy-trust-pre", Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	hPre := preOpened.Session.Session
	c.snapshot(hPre)
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hPre, OperationID: "trust-op-pre-prompt", RouteID: flash.RouteID, Thinking: "low", Intent: "next", Text: "after-model-switch",
	})
	waitOpState(t, c, "trust-op-pre-prompt", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c, hPre, "reply:gemini-4-flash:low:after-model-switch")
	c.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: hPre}, nil)
	t.Setenv("FAKE_AGY_PERM_DURING_SET_CONFIG", "")

	// 4b. Permission arriving after session.abort (session/cancel sent) before
	// session/prompt returns must be cancelled at source, never auto-approved!
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "trust-op-post-cancel", RouteID: flash.RouteID, Thinking: "low", Intent: "next", Text: "perm-after-cancel:now",
	})
	busySnap := c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		if !s.Meta.Busy {
			return false
		}
		for _, it := range s.Items {
			if it.Role == "assistant" && strings.Contains(it.Text, "armed") {
				return true
			}
		}
		return false
	})
	abortEpoch := busySnap.Meta.BindingEpoch
	c.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &abortEpoch}, nil)
	stAbort := waitOpState(t, c, "trust-op-post-cancel", func(s proto.OperationStatus) bool { return s.State == "failed" })
	require.That(t, stAbort.Reason == "interrupted", stAbort)

	// 5. Live revocation on the already-open writer takes effect immediately without restart.
	writeJSON(t, cfgPath, map[string]any{
		"backendTrust": map[string]any{"agy": map[string]any{"trustedDirectories": []string{}}},
	})
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "trust-op-revoked", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "perm-parallel:2",
	})
	// Both parallel permissions are shown; trusting the first auto-approves the already-pending second.
	pair := c.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 }).Meta.Dialogs
	require.That(t, pair[0].TrustDirectory == cwd && pair[1].TrustDirectory == cwd, pair)
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: pair[0].ID, BindingEpoch: &pair[0].BindingEpoch, TrustDirectory: true,
	}, nil)
	waitOpState(t, c, "trust-op-revoked", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c, h, "perm-parallel-result:selected:opt-allow-once,selected:opt-allow-once")

	// 6. Trust survives daemon restart on the exact cwd, while child directories do not inherit it.
	_ = c.c.CloseNow()
	stop1()

	f2, _ := startAgyFixture(t, stateDir, root, cwd)
	c2 := f2.connect(t)
	pv2 := callResult[proto.ModelsPreviewResult](c2, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon2 := findRoute(t, pv2.Routes, "agy", "gemini-4-neon")

	reopened := callResult[proto.SessionOpened](c2, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	h2 := reopened.Session.Session
	c2.snapshot(h2)
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h2, OperationID: "trust-op-restarted", RouteID: neon2.RouteID, Thinking: "high", Intent: "next", Text: "perm:run_command",
	})
	waitOpState(t, c2, "trust-op-restarted", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c2, h2, "perm-result:selected:opt-allow-once")

	// Descendant directory must NOT inherit cwd trust.
	pvChild := callResult[proto.ModelsPreviewResult](c2, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: child})
	neonChild := findRoute(t, pvChild.Routes, "agy", "gemini-4-neon")
	childOpened := callResult[proto.SessionOpened](c2, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "agy-trust-child", Cwd: child, RouteID: neonChild.RouteID, Thinking: "high",
	})
	hChild := childOpened.Session.Session
	c2.snapshot(hChild)
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hChild, OperationID: "trust-op-child-manual", RouteID: neonChild.RouteID, Thinking: "high", Intent: "next", Text: "perm:run_command",
	})
	dChild := c2.singleRouteDialog(hChild, 3*time.Second)
	require.That(t, dChild.TrustDirectory == child, dChild)
	c2.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hChild, Dialog: dChild.ID, BindingEpoch: &dChild.BindingEpoch, Value: &allowOnce,
	}, nil)
	waitOpState(t, c2, "trust-op-child-manual", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c2, hChild, "perm-result:selected:opt-allow-once")
	require.That(t, countAssistant(c2, hChild, "perm-result:selected:opt-allow-once") == 1, "child manual count")

	// 7. Scoped global backendTrust.agy.trustAll enables auto-approval on child dir
	// even when trustedDirectories is empty, and MUST send exact opt-allow-once.
	writeJSON(t, cfgPath, map[string]any{
		"backendTrust": map[string]any{"agy": map[string]any{"trustAll": true, "trustedDirectories": []string{}}},
	})
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hChild, OperationID: "trust-op-global", RouteID: neonChild.RouteID, Thinking: "high", Intent: "next", Text: "perm:run_command",
	})
	waitOpState(t, c2, "trust-op-global", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c2.until(hChild, 3*time.Second, func(s proto.Snapshot) bool {
		if s.Meta.Busy {
			return false
		}
		n := 0
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "perm-result:selected:opt-allow-once" {
				n++
			}
		}
		return n == 2
	})

	// Under global trustAll:
	// - multiple allow_once options STILL require manual selection (no TrustDirectory)
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hChild, OperationID: "trust-op-global-multi", RouteID: neonChild.RouteID, Thinking: "high", Intent: "next", Text: "perm-multi-allow",
	})
	dmGlobal := c2.singleRouteDialog(hChild, 3*time.Second)
	require.That(t, dmGlobal.Method == "select" && dmGlobal.TrustDirectory == "", dmGlobal)
	c2.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: hChild, Dialog: dmGlobal.ID, BindingEpoch: &dmGlobal.BindingEpoch, TrustDirectory: true,
	})
	pickHost := "Allow once (host)"
	c2.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hChild, Dialog: dmGlobal.ID, BindingEpoch: &dmGlobal.BindingEpoch, Value: &pickHost,
	}, nil)
	waitOpState(t, c2, "trust-op-global-multi", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c2, hChild, "perm-result:selected:opt-allow-host")

	// - always-only, colliding allow_once/allow_always optionId, and missing sessionId
	//   are ALL cancelled at source even with trustAll: true
	for _, tc := range []struct{ op, prompt string }{
		{"trust-op-global-always", "perm-always-only"},
		{"trust-op-global-dup", "perm-dup-opt-id"},
		{"trust-op-global-nosid", "perm-missing-session"},
	} {
		callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: hChild, OperationID: tc.op, RouteID: neonChild.RouteID, Thinking: "high", Intent: "next", Text: tc.prompt,
		})
		waitOpState(t, c2, tc.op, func(s proto.OperationStatus) bool { return s.State == "completed" })
	}
	c2.until(hChild, 3*time.Second, func(s proto.Snapshot) bool {
		if s.Meta.Busy {
			return false
		}
		n := 0
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "perm-result:cancelled:" {
				n++
			}
		}
		return n == 3
	})

	// - ordinary question / elicitation reverse RPC is NEVER auto-answered
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hChild, OperationID: "trust-op-global-elicit", RouteID: neonChild.RouteID, Thinking: "high", Intent: "next", Text: "reverse-elicitation",
	})
	waitOpState(t, c2, "trust-op-global-elicit", func(s proto.OperationStatus) bool { return s.State == "completed" })
	waitAssistant(c2, hChild, "elicitation-rejected:-32601")

	// Disabling backendTrust.agy.trustAll restores manual approval immediately on live writer.
	writeJSON(t, cfgPath, map[string]any{
		"backendTrust": map[string]any{"agy": map[string]any{"trustAll": false, "trustedDirectories": []string{}}},
	})
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hChild, OperationID: "trust-op-global-revoked", RouteID: neonChild.RouteID, Thinking: "high", Intent: "next", Text: "perm:run_command",
	})
	dRevoked := c2.singleRouteDialog(hChild, 3*time.Second)
	require.That(t, dRevoked.TrustDirectory == child, dRevoked)
	c2.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hChild, Dialog: dRevoked.ID, BindingEpoch: &dRevoked.BindingEpoch, Cancelled: true,
	}, nil)
	waitOpState(t, c2, "trust-op-global-revoked", func(s proto.OperationStatus) bool { return s.State == "completed" })

	// Verify native wire trace: pre-prompt and post-cancel were strictly cancelled,
	// and ZERO allow_always replies were ever written across the entire run.
	traceRaw, err := os.ReadFile(traceFile)
	require.NoError(t, err)
	permReplies := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(traceRaw)), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &rec))
		if rec["event"] != "perm_reply" {
			continue
		}
		id, _ := rec["toolCallId"].(string)
		outcome, _ := rec["outcome"].(string)
		optID, _ := rec["optionId"].(string)
		require.That(t, optID != "opt-allow-always" && optID != "opt-shared", "forbidden native option sent", rec)
		permReplies[id] = append(permReplies[id], outcome+":"+optID)
	}
	require.That(t, slices.Equal(permReplies["perm-pre-prompt"], []string{"cancelled:"}), permReplies["perm-pre-prompt"])
	require.That(t, slices.Equal(permReplies["perm-post-cancel"], []string{"cancelled:"}), permReplies["perm-post-cancel"])
}

func TestAgyCodexTrustIsolationAndUpgradeWire(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	for _, p := range []string{stateDir, cwd} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	cfgPath := filepath.Join(stateDir, proto.DaemonConfigFile)

	// Start with an existing Codex-era mogud.json trusting cwd AND trustAll: true.
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":           true,
		"trustedDirectories": []string{cwd},
	})

	// Run AGY and legacy top-level trust (Codex) against the same mogud.json stateDir
	// to verify upgrade isolation, live toggle independence, and locked config writes.
	cx := newDialogBackendKind("codex", "codex")
	fAgy, stopAgy := startAgyFixture(t, stateDir, root, cwd)
	defer stopAgy()
	cxCfg := routeWireConfig(t, base, driver.Instance{ID: "codex", Kind: "codex", Driver: cx, Health: driver.Ready})
	fCx, stopCx := recoveryDaemon(t, cxCfg)
	defer stopCx()

	cAgy := fAgy.connect(t)
	cCx := recoveryPeer(t, fCx)

	pvAgy := callResult[proto.ModelsPreviewResult](cAgy, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pvAgy.Routes, "agy", "gemini-4-neon")
	agyOpen := callResult[proto.SessionOpened](cAgy, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "iso-agy-1", Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	hAgy := agyOpen.Session.Session
	cAgy.snapshot(hAgy)

	hCx, cxWriter := cx.openTrustSession(cCx, cwd, "iso-cx-1")

	// 1. Upgrade check: top-level trustAll + trustedDirectories auto-approves Codex,
	//    but MUST NOT auto-approve AGY!
	dCx1 := driver.Dialog{ID: "cx-1", Title: "cx-1", Method: "confirm", ApprovalType: "commandExecution", CanApproveOnce: true}
	require.NoError(t, cx.Emit(cxWriter.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "t1", ItemID: "cx-1", Dialog: &dCx1}))
	aCx1 := cx.takeAnswer(t, "codex should stay auto-approved", "cx-1")
	require.That(t, aCx1.ID == "cx-1" && aCx1.ApproveOnce, aCx1)
	cx.results <- nil

	callResult[proto.OperationStatus](cAgy, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hAgy, OperationID: "iso-agy-upgrade", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "perm:run_command",
	})
	dlgAgy := cAgy.singleRouteDialog(hAgy, 3*time.Second)
	require.That(t, dlgAgy.Method == "select" && dlgAgy.TrustDirectory == cwd, dlgAgy)

	// 2. Explicitly grant AGY directory trust; verify Codex top-level config is preserved
	//    and AGY saves strictly under backendTrust.agy.
	cAgy.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hAgy, Dialog: dlgAgy.ID, BindingEpoch: &dlgAgy.BindingEpoch, TrustDirectory: true,
	}, nil)
	waitOpState(t, cAgy, "iso-agy-upgrade", func(s proto.OperationStatus) bool { return s.State == "completed" })
	cfg, err := daemon.LoadConfig(stateDir)
	require.NoError(t, err)
	require.That(t, cfg.TrustAll && slices.Equal(cfg.TrustedDirectories, []string{cwd}), cfg)
	require.That(t, !cfg.BackendTrust["agy"].TrustAll && slices.Equal(cfg.BackendTrust["agy"].TrustedDirectories, []string{cwd}), cfg.BackendTrust)

	// 3. Independently disable AGY while keeping Codex top-level trust enabled:
	//    AGY returns to manual approval, Codex continues auto-approving!
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":           true,
		"trustedDirectories": []string{cwd},
		"backendTrust":       map[string]any{"agy": map[string]any{"trustAll": false, "trustedDirectories": []string{}}},
	})
	dCx2 := driver.Dialog{ID: "cx-2", Title: "cx-2", Method: "confirm", ApprovalType: "commandExecution", CanApproveOnce: true}
	require.NoError(t, cx.Emit(cxWriter.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "t1", ItemID: "cx-2", Dialog: &dCx2}))
	aCx2 := cx.takeAnswer(t, "codex must remain unaffected by AGY revocation", "cx-2")
	require.That(t, aCx2.ID == "cx-2" && aCx2.ApproveOnce, aCx2)
	cx.results <- nil

	callResult[proto.OperationStatus](cAgy, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hAgy, OperationID: "iso-agy-disabled", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "perm:run_command",
	})
	dlgAgy2 := cAgy.singleRouteDialog(hAgy, 3*time.Second)
	require.That(t, dlgAgy2.TrustDirectory == cwd, dlgAgy2)
	cAgy.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hAgy, Dialog: dlgAgy2.ID, BindingEpoch: &dlgAgy2.BindingEpoch, Cancelled: true,
	}, nil)
	waitOpState(t, cAgy, "iso-agy-disabled", func(s proto.OperationStatus) bool { return s.State == "completed" })

	// 4. Conversely, disable Codex top-level trust while enabling AGY backendTrust.agy:
	//    Codex prompts manually (does NOT inherit backendTrust.agy), AGY auto-approves!
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":           false,
		"trustedDirectories": []string{},
		"backendTrust":       map[string]any{"agy": map[string]any{"trustAll": true, "trustedDirectories": []string{cwd}}},
	})
	dCx3 := driver.Dialog{ID: "cx-3", Title: "cx-3", Method: "confirm", ApprovalType: "commandExecution", CanApproveOnce: true}
	require.NoError(t, cx.Emit(cxWriter.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "t1", ItemID: "cx-3", Dialog: &dCx3}))
	shownCx := cCx.singleRouteDialog(hCx, 2*time.Second)
	require.That(t, shownCx.Title == "cx-3" && shownCx.TrustDirectory == cwd, shownCx)
	no := false
	cx.results <- nil
	cCx.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hCx, Dialog: shownCx.ID, BindingEpoch: &shownCx.BindingEpoch, Confirmed: &no,
	}, nil)
	aCx3 := cx.takeAnswer(t, "codex manual decline", "cx-3")
	require.That(t, aCx3.ID == "cx-3" && !aCx3.ApproveOnce && aCx3.Confirmed != nil && !*aCx3.Confirmed, aCx3)

	callResult[proto.OperationStatus](cAgy, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: hAgy, OperationID: "iso-agy-enabled", RouteID: neon.RouteID, Thinking: "high", Intent: "next", Text: "perm:run_command",
	})
	waitOpState(t, cAgy, "iso-agy-enabled", func(s proto.OperationStatus) bool { return s.State == "completed" })
	cAgy.until(hAgy, 3*time.Second, func(s proto.Snapshot) bool {
		if s.Meta.Busy {
			return false
		}
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "perm-result:selected:opt-allow-once" {
				return true
			}
		}
		return false
	})
}
