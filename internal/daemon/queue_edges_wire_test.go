//go:build linux

package daemon_test

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Both native peers are subprocesses. Their command journals and native
// session files are independent of Mogu's operation ledger and projections.
type edgeFixture struct {
	fixture
	pi, cx, cxHome string
	w              *wire
	cfg            daemon.Config
	stop           func()
}

func queueEdgeFixture(t *testing.T) edgeFixture { return edgeBackendFixture(t) }

// Keep native peer paths short, including any Unix sockets.
func wireTestRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "mogu-e2e.")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	return root
}

func mixedBackendDirs(t *testing.T, piDir string) (root, agent, cx string) {
	t.Helper()
	root = wireTestRoot(t)
	home := filepath.Join(root, "home")
	agent, cx = filepath.Join(root, piDir), filepath.Join(root, "cx")
	for _, p := range []string{home, agent, cx} {
		require.NoError(t, os.Mkdir(p, 0700))
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", cx)
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	return root, agent, cx
}

func handoffPeerScripts(t *testing.T) (string, string) {
	t.Helper()
	return fixtureScript(t, "testdata/handoff_pi.py"), fixtureScript(t, "../../tests/fake_codex_app_server.py")
}

func edgeBackendConfig(t *testing.T) daemon.Config {
	t.Helper()
	root, agent, cx := mixedBackendDirs(t, "agent")
	piBin, cxBin := handoffPeerScripts(t)
	writeTransferModels(t, agent, 200000)
	return daemon.Config{
		Token: "secret", StateDir: filepath.Join(root, "state"), Cwd: root, NoPlanUsage: true,
		BackendConfigs: []daemon.BackendConfig{
			{ID: "pi", Driver: "pi", Enabled: true, Root: agent, Bin: piBin},
			{ID: "cx", Driver: "codex", Enabled: true, Root: cx, Bin: cxBin},
		},
	}
}

func edgeBackendFixture(t *testing.T, configure ...func(*daemon.Config)) edgeFixture {
	t.Helper()
	cfg := edgeBackendConfig(t)
	cx := cfg.BackendConfigs[1].Root
	for _, setup := range configure {
		setup(&cfg)
	}
	ef := edgeFixture{cxHome: cx, cfg: cfg}
	routes := ef.startWithRoutes(t)
	require.That(t, ef.pi != "" && ef.cx != "", routes)
	return ef
}

// Pi-only receipt tests do not need an unrelated app-server model preview.
func piEdgeFixture(t *testing.T) edgeFixture {
	t.Helper()
	cfg := edgeBackendConfig(t)
	cfg.BackendConfigs = cfg.BackendConfigs[:1]
	ef := edgeFixture{cfg: cfg}
	routes := ef.startWithRoutes(t)
	require.That(t, ef.pi != "" && ef.cx == "", routes)
	return ef
}

func (ef *edgeFixture) startWithRoutes(t *testing.T) []proto.ModelRoute {
	t.Helper()
	restartEdge(t, ef)
	pv := callResult[proto.ModelsPreviewResult](ef.w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: ef.root})
	ef.bindEdgeRoutes(pv.Routes)
	return pv.Routes
}

func (ef *edgeFixture) bindEdgeRoutes(routes []proto.ModelRoute) {
	for _, r := range routes {
		switch r.Model {
		case "fixture-model":
			ef.pi = r.RouteID
		case "codex-fixture":
			ef.cx = r.RouteID
		}
	}
}
func (e edgeFixture) newEdgeSession(route, id string) proto.SessionInfo {
	e.w.t.Helper()
	return callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: route}).Session
}

func requireSubmitBusy(w *wire, in proto.SubmitParams) {
	w.t.Helper()
	err := w.wait(w.send(proto.MethodSessionSubmit, in), nil)
	require.That(w.t, err != nil && err.Code == proto.CodeBusy && err.NotDelivered, err)
	w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: in.OperationID})
}

// Check the exact native order, including which prompts reused an active run.
func (e edgeFixture) requirePiDelivery(t *testing.T, texts []string, streaming ...int) {
	t.Helper()
	prompts := wireCommands(t, e.root, "prompt")
	require.That(t, len(prompts) == len(texts), prompts, texts)
	for i, c := range prompts {
		require.That(t, c["message"] == texts[i], i, c)
		behavior, present := c["streamingBehavior"]
		if slices.Contains(streaming, i) {
			require.That(t, behavior == "steer", i, c)
		} else {
			require.That(t, !present, i, c)
		}
	}
}

func (e edgeFixture) submit(h, r, id, text, want string) {
	e.w.t.Helper()
	op := callResult[proto.OperationStatus](e.w, "session.submit", proto.SubmitParams{Session: h, RouteID: r, OperationID: id, Text: text})
	require.That(e.w.t, op.State == want && op.RouteID == r, id, op)
}
func (e edgeFixture) submitCompleted(t *testing.T, h, route, id, text string) {
	t.Helper()
	e.submit(h, route, id, text, "accepted")
	e.await(t, id, "completed")
}
func (e edgeFixture) op(id string) proto.OperationStatus {
	return callResult[proto.OperationStatus](e.w, "operations.get", proto.OperationRef{OperationID: id})
}
func (e edgeFixture) await(t *testing.T, id, state string) proto.OperationStatus {
	t.Helper()
	var op proto.OperationStatus
	waitFor(t, 5*time.Second, id+" "+state, func() bool {
		op = e.op(id)
		require.That(t, (op.State != "failed" || state == "failed") && (op.State != "completed" || state != "failed"), id, op)
		return op.State == state
	})
	return op
}
func (e edgeFixture) awaitPublished(t *testing.T, session string) proto.SessionMeta {
	t.Helper()
	return e.w.until(session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Source != ""
	}).Meta
}

func readEdgeFile(path string) ([]byte, error) {
	if filepath.Base(path) != "wire.jsonl" {
		return os.ReadFile(path)
	}
	// A single fake_rpc.py append can be partially visible across a page boundary.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

func edgeRows(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := readEdgeFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	var rows []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		var r map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &r))
		rows = append(rows, r)
	}
	return rows
}
func (e edgeFixture) piCalls(t *testing.T) (pid int, inputs []string) {
	for _, r := range edgeRows(t, filepath.Join(e.root, "wire.jsonl")) {
		if r["kind"] == "start" {
			pid = int(r["pid"].(float64))
		}
		if c, ok := r["command"].(map[string]any); ok && c["type"] == "prompt" {
			inputs = append(inputs, c["message"].(string))
		}
	}
	return
}
func (e edgeFixture) piControlRef(t *testing.T) proto.SessionInfo {
	t.Helper()
	pid, _ := e.piCalls(t)
	return proto.SessionInfo{NativeID: strconv.Itoa(pid)}
}
func (e edgeFixture) cxCount(t *testing.T, act string) int {
	n := 0
	for _, r := range edgeRows(t, filepath.Join(e.cxHome, "fixture-counts.jsonl")) {
		if r["action"] == act {
			n++
		}
	}
	return n
}
func edgeFileSet(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return err
	}))
	return files
}
func edgeAnswer(w *wire, h string, d proto.Dialog) {
	yes := true
	w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &yes}, nil)
}

// The Pi preview omits input. Only the live peer can confirm image support.
func reopenPiAfterText(t *testing.T) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	e := queueEdgeFixture(t)
	info := e.newEdgeSession(e.pi, "new-pi")
	e.submitCompleted(t, info.Session, e.pi, "text", "hello")
	e.awaitPublished(t, info.Session)
	e.stop()
	restartEdge(t, &e)
	return e, coldEdge(t, e, info.LogicalID)
}

func TestReopenedPiImageWithIncompletePreview(t *testing.T) {
	e, m := reopenPiAfterText(t)
	img := view.Image{MimeType: "image/png", Data: journeyPNG}
	callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: m.Session, RouteID: e.pi, OperationID: "image", Text: "see attached", Images: []view.Image{img}})
	e.await(t, "image", "completed")
	e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return slices.ContainsFunc(s.Items, func(i view.Item) bool {
			return i.Role == "user" && i.Text == "see attached [image1]" && slices.Equal(i.Images, []view.Image{img})
		})
	})
}

func TestPiLiveImageRefusalOverridesIncompletePreview(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_TEXT_ONLY", "1")
	e, m := reopenPiAfterText(t)
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: m.Session, RouteID: e.pi, OperationID: "image", Text: "do not send", Images: []view.Image{{MimeType: "image/png", Data: journeyPNG}}})
	_, prompts := e.piCalls(t)
	require.That(t, op.State == "failed" && op.NotDelivered && op.Reason == "unsupported_images" && e.op("image") == op && slices.Equal(prompts, []string{"hello"}), op, prompts)
}

func TestMultiBackendDirectRoundTrip(t *testing.T) {
	e := queueEdgeFixture(t)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
	writer := e.connect(t)
	original := writer.create()
	h := original.Session
	first := writer.turn(original, "prior question")
	usersUntil(writer, h, 1, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Items) >= 2 })
	writer.waitCompleted(t, &first, first.OperationID, 3*time.Second, "first turn settled")
	opened := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: original.LogicalID})
	require.That(t, opened.Session.Session == h && opened.Session.NativeID == original.NativeID, opened)
	held := writer.turn(original, "/fixture-hold")
	writer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy })
	srcPID, initial := e.piCalls(t)
	require.That(t, slices.Equal(initial, []string{"prior question", "/fixture-hold"}), initial)
	e.control(t, e.piControlRef(t), `{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Continue?"}`)
	s := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	one := writer.submitParams(original, "message one")
	two := localInput(s.Meta, e.pi, "second", "message two")
	requireSubmitBusy(writer, one)
	requireSubmitBusy(e.w, two)
	e.requirePiInputs(t, initial...)
	require.That(t, e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0, "dialog started another writer")
	edgeAnswer(e.w, h, s.Meta.Dialogs[0])
	e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	e.requirePiInputs(t, initial...)
	// Rejection did not reserve either ID; both peers can now deliver directly.
	a := callResult[proto.OperationStatus](writer, proto.MethodSessionSubmit, one)
	b := e.local(two)
	require.That(t, a.OperationID == one.OperationID && a.State == "completed" &&
		b.OperationID == two.OperationID && b.State == "completed", a, b)
	require.That(t, e.op(held.OperationID) == held && e.w.snapshot(h).Meta.Busy, "delivery ended the active turn")
	want := []string{"prior question", "/fixture-hold", one.Text, two.Text}
	e.requirePiDelivery(t, want, 2, 3)
	e.settle(t)
	e.await(t, held.OperationID, "completed")
	require.That(t, e.local(one) == a && e.local(two) == b, "replay changed delivery receipts")
	require.That(t, alive(srcPID) && starts(t, e.root) == 1, "unexpected backend start")

	// An unkeyed error ends the root turn, not a completed native injection.
	e.submit(h, e.pi, "resumed", "/fixture-hold", "accepted")
	tail := e.submitNext(h, "tail", "adjust again")
	require.That(t, tail.State == "completed", tail)
	e.control(t, e.piControlRef(t), `{"type":"message_end","message":{"role":"assistant","stopReason":"error","content":[]}}`, `{"type":"agent_end"}`, `{"type":"agent_settled"}`)
	failed := e.await(t, "resumed", "failed")
	require.That(t, !failed.NotDelivered && failed.Reason == "turn_failed" && e.op("tail") == tail && !e.w.snapshot(h).Meta.Busy, failed)
	e.requirePiDelivery(t, append(want, "/fixture-hold", "adjust again"), 2, 3, 5)
	require.That(t, starts(t, e.root) == 1 && e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0, "unexpected native dispatch")
}

func TestCodexDirectDeliveryTargetsActiveTurn(t *testing.T) {
	e := queueEdgeFixture(t)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true})
	m := e.w.snapshot(e.newEdgeSession(e.cx, "codex").Session).Meta
	start := localInput(m, e.cx, "start", "begin")
	adjust := localInput(m, e.cx, "adjust", "change direction")
	a := e.local(start)
	require.That(t, a.State == "accepted" && a.NativeReceipt != "", a)
	b := e.local(adjust)
	require.That(t, b.State == "accepted" && b.NativeReceipt == a.NativeReceipt && e.local(adjust) == b, a, b)
	active := e.w.snapshot(m.Session).Meta
	require.That(t, active.Busy && slices.Equal(active.PendingOperations, []proto.OperationStatus{a, b}), active)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session, Operation: a.OperationID, BindingEpoch: &active.BindingEpoch}, nil)
	for _, in := range []proto.SubmitParams{start, adjust} {
		op := e.await(t, in.OperationID, "failed")
		require.That(t, op.Reason == "interrupted" && op.NativeReceipt == a.NativeReceipt && e.local(in) == op, op)
	}
	var calls []string
	for _, row := range edgeRows(t, filepath.Join(e.cxHome, "fixture-counts.jsonl")) {
		if action, _ := row["action"].(string); strings.HasPrefix(action, "turn/") {
			require.That(t, row["turn"] == a.NativeReceipt && row["thread"] == m.NativeID, row, a)
			calls = append(calls, action)
		}
	}
	require.That(t, slices.Equal(calls, []string{"turn/start", "turn/steer", "turn/interrupt"}) && e.cxCount(t, "create") == 1, calls)
	e.requirePiInputs(t)
}

func TestPiAbortSettledBeforeAck(t *testing.T) {
	for _, earlyIdle := range []bool{true, false} {
		t.Run("early-idle-"+strconv.FormatBool(earlyIdle), func(t *testing.T) { piAbortBarrier(t, earlyIdle) })
	}
}

func piAbortBarrier(t *testing.T, earlyIdle bool) {
	t.Helper()
	t.Setenv("MOGU_TEST_ABORT_BARRIER", "1")
	e := queueEdgeFixture(t)
	o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, RouteID: e.pi})
	h := o.Session.Session
	e.w.snapshot(h)
	e.submit(h, e.pi, "active", "/fixture-hold", "accepted")
	allow := func(name string) {
		require.NoError(t, os.WriteFile(filepath.Join(e.root, name), nil, 0600))
	}
	if earlyIdle {
		allow("allow-abort-idle")
	}
	logical := e.w.snapshot(h).Meta.LogicalID
	id := e.w.send("session.abort", proto.SessionRef{Session: h})
	waitFixtureMarker(t, 3*time.Second, "get_state while abort ACK withheld", e.root, "abort-idle-probed")
	waitFor(t, 3*time.Second, "abort settlement probe completed before ACK", func() bool {
		return daemon.PiProbeRefused(e.s, logical)
	})
	require.That(t, e.op("active").State == "accepted", "settled turn while abort was still in flight")
	requireSubmitBusy(e.w, localInput(e.w.snapshot(h).Meta, e.pi, "during-stop", "must not send"))
	allow("allow-abort-ack")
	e.w.mustWait(id, nil)
	if !earlyIdle {
		require.That(t, e.op("active").State == "accepted" && e.w.snapshot(h).Meta.Busy, "ACK without independent idle proof settled the turn")
		requireSubmitBusy(e.w, localInput(e.w.snapshot(h).Meta, e.pi, "during-settle", "must not send"))
		allow("allow-abort-idle")
	}
	op := e.await(t, "active", "failed")
	require.That(t, op.Reason == "interrupted", op)
	m := e.w.snapshot(h).Meta
	require.That(t, !m.Busy && m.Status == proto.StatusIdle && len(m.PendingOperations) == 0, "aborted turn did not leave an idle session", m)
	rows := liveList(e.w)
	require.That(t, len(rows) == 1 && rows[0].Session == h && rows[0].Status == proto.StatusIdle, "sessions.live still working", rows)
	_, calls := e.piCalls(t)
	require.That(t, commands(t, e.root, "abort") == 1 && slices.Equal(calls, []string{"/fixture-hold"}) && e.cxCount(t, "turn/start") == 0, "unexpected native calls after abort", calls)
	require.That(t, commands(t, e.root, "get_commands") == 0, "abort looked up extension commands")
}

func TestMultiBackendDirectStopEdges(t *testing.T) {
	for _, mode := range []string{"failed", "native_aborted", "settled_aborted", "abort", "force_close"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, RouteID: e.pi})
			h := o.Session.Session
			s := e.w.snapshot(h)
			id := s.Meta.LogicalID
			e.submitCompleted(t, h, e.pi, "prior", "already confirmed")
			prior := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) == 2 && s.Items[1].Text == "Fixture prompt completed" }).Items
			prefix, err := os.ReadFile(o.Session.File)
			require.That(t, err == nil && strings.Contains(string(prefix), "already confirmed") && strings.Contains(string(prefix), "Fixture prompt completed"), "initial native history not confirmed", err)
			e.submit(h, e.pi, "active", "/fixture-hold", "accepted")
			ref := e.piControlRef(t)
			delivered := e.submitNext(h, "adjust", "change direction")
			require.That(t, delivered.State == "completed" && e.op("active").State == "accepted", delivered)
			e.requirePiDelivery(t, []string{"already confirmed", "/fixture-hold", "change direction"}, 2)
			switch mode {
			case "failed":
				e.control(t, ref, `{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error"}}`, `{"type":"agent_settled"}`)
			case "settled_aborted":
				e.control(t, ref, `{"type":"agent_settled","aborted":true}`)
			case "native_aborted":
				e.control(t, ref, `{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"aborted"}}`, `{"type":"agent_settled"}`)
			case "abort":
				e.w.call("session.abort", proto.SessionRef{Session: h}, nil)
			case "force_close":
				e.w.call("session.close", proto.SessionCloseParams{Session: h, Force: true}, nil)
			}
			op := e.await(t, "active", "failed")
			reason := "interrupted"
			if mode == "failed" {
				reason = "turn_failed"
			}
			require.That(t, op.Reason == reason && e.op("adjust") == delivered, op, delivered)
			if mode != "force_close" {
				e.w.call("session.close", proto.SessionCloseParams{Session: h, Force: true}, nil)
			}
			e.w.call("session.open", proto.SessionOpenParams{LogicalID: id}, &o)
			cold := e.w.snapshot(o.Session.Session)
			require.That(t, len(cold.Items) >= 2 && cold.Items[0].Text == prior[0].Text && cold.Items[1].Text == prior[1].Text && e.op("prior").State == "completed", "confirmed history changed")
			disk, err := os.ReadFile(o.Session.File)
			require.That(t, err == nil && strings.HasPrefix(string(disk), string(prefix)), "confirmed native prefix changed", err)
			require.That(t, e.submitNext(o.Session.Session, "adjust", "change direction") == delivered, "replay changed receipt")
			e.requirePiDelivery(t, []string{"already confirmed", "/fixture-hold", "change direction"}, 2)
			require.That(t, e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0, "extra native dispatch")
		})
	}
}
