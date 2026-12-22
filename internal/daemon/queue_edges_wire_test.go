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
	root, err := os.MkdirTemp("/tmp", "mogu-e2e.")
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
		Token: "secret", StateDir: filepath.Join(root, "state"), Cwd: root, NoPlanUsage: true, DefaultBackend: "pi",
		BackendConfigs: []daemon.BackendConfig{
			{ID: "pi", Driver: "pi", Enabled: true, Root: agent, Bin: piBin},
			{ID: "cx", Driver: "codex", Enabled: true, Root: cx, Bin: cxBin},
		},
	}
}

func edgeBackendFixture(t *testing.T, configure ...func(*daemon.Config)) edgeFixture {
	t.Helper()
	cfg := edgeBackendConfig(t)
	root, cx := cfg.Cwd, cfg.BackendConfigs[1].Root
	for _, setup := range configure {
		setup(&cfg)
	}
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	pv := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: root})
	ef := edgeFixture{fixture: f, cxHome: cx, w: w, cfg: cfg, stop: stop}
	ef.bindEdgeRoutes(pv.Routes)
	require.That(t, ef.pi != "" && ef.cx != "", pv.Routes)
	return ef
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
	return callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: route, CreationID: id}).Session
}

func (e edgeFixture) pick(h, r string, v uint64) uint64 {
	res := callResult[proto.SelectionResult](e.w, "session.selectRoute", proto.SelectRouteParams{Session: h, RouteID: r, ExpectedSelectionVersion: &v})
	return res.SelectionVersion
}
func (e edgeFixture) submit(h, r, id, text string, v uint64, want string) {
	e.w.t.Helper()
	op := callResult[proto.OperationStatus](e.w, "session.submit", proto.SubmitParams{Session: h, RouteID: r, ExpectedSelectionVersion: &v, OperationID: id, Text: text, Intent: "next"})
	require.That(e.w.t, op.State == want && op.RouteID == r, id, op)
}
func (e edgeFixture) submitCompleted(t *testing.T, h, route, id, text string, version uint64) {
	t.Helper()
	e.submit(h, route, id, text, version, "accepted")
	e.await(t, id, "completed")
}
func (e edgeFixture) handoffTarget(t *testing.T, source, id string) proto.SessionMeta {
	t.Helper()
	op := e.op(id)
	require.That(t, op.LogicalID == source && op.TargetLogicalID != "" && op.TargetLogicalID != source, op)
	return coldEdge(t, e, op.TargetLogicalID)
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
	e.submitCompleted(t, info.Session, e.pi, "text", "hello", info.SelectionVersion)
	e.await(t, "new-pi", "bound")
	e.stop()
	restartEdge(t, &e)
	return e, coldEdge(t, e, info.LogicalID)
}

func TestReopenedPiImageWithIncompletePreview(t *testing.T) {
	e, m := reopenPiAfterText(t)
	img := view.Image{MimeType: "image/png", Data: journeyPNG}
	callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: m.Session, RouteID: e.pi, ExpectedSelectionVersion: &m.SelectionVersion, OperationID: "image", Text: "see attached", Images: []view.Image{img}, Intent: "next"})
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
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: m.Session, RouteID: e.pi, ExpectedSelectionVersion: &m.SelectionVersion, OperationID: "image", Text: "do not send", Images: []view.Image{{MimeType: "image/png", Data: journeyPNG}}, Intent: "next"})
	_, prompts := e.piCalls(t)
	require.That(t, op.State == "failed" && op.Reason == "unsupported_images" && slices.Equal(prompts, []string{"hello"}), op, prompts)
}

func TestMultiBackendQueueRoundTripNativeFollowUp(t *testing.T) {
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
	follow := submitParams(original, "native followup")
	follow.Intent = "followUp"
	receipt := callResult[proto.OperationStatus](writer, proto.MethodSessionSubmit, follow)
	require.That(t, receipt.OperationID == follow.OperationID && receipt.State == "accepted", receipt)
	s := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && slices.Equal(s.Meta.FollowUp, []string{"native followup"})
	})
	srcPID, initial := e.piCalls(t)
	require.That(t, slices.Equal(initial, []string{"prior question", "/fixture-hold", "native followup"}), initial)
	v := e.pick(h, e.cx, s.Meta.SelectionVersion)
	e.submit(h, e.cx, "m1", "message one", v, "queued")
	e.submit(h, e.cx, "next", "queued behind approval", v, "queued")
	checkHeld := func() {
		t.Helper()
		_, got := e.piCalls(t)
		require.That(t, slices.Equal(initial, got) && e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0 && e.op("m1").State == "queued" && e.op("next").State == "queued", "queue escaped native barrier", got)
	}
	checkHeld()
	edgeAnswer(e.w, h, s.Meta.Dialogs[0])
	e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 && len(s.Meta.FollowUp) == 1 })
	checkHeld()
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(srcPID)}, `{"type":"fixture_drain_followup"}`)
	op := e.await(t, "m1", "accepted")
	require.That(t, e.op(held.OperationID).State == "completed" && e.op(follow.OperationID).State == "completed", "native run not settled before handoff")
	require.That(t, op.TargetLogicalID != "" && op.TargetLogicalID != opened.Session.LogicalID, op)
	target := coldEdge(t, e, op.TargetLogicalID)
	d := e.w.singleRouteDialog(target.Session, 5*time.Second)
	require.That(t, len(e.w.snapshot(h).Meta.Dialogs) == 0 && e.op("next").State == "queued" && alive(srcPID) && starts(t, e.root) == 1 && e.cxCount(t, "turn/start") == 1, "approval leaked, source retired or queue overtaken")
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
	edgeAnswer(e.w, target.Session, d)
	e.await(t, "m1", "completed")
	require.That(t, e.await(t, "next", "completed").TargetLogicalID == target.LogicalID)
	v = e.pick(target.Session, e.pi, target.SelectionVersion)
	e.submitCompleted(t, target.Session, e.pi, "m2", "message two", v)
	back := e.handoffTarget(t, target.LogicalID, "m2")
	require.That(t, back.LogicalID != opened.Session.LogicalID && back.Source == "pi", back)
	piDir, cxDir := filepath.Join(e.agent, "sessions"), filepath.Join(e.cxHome, "fixture-threads")
	before, files := edgeFileSet(t, piDir), edgeFileSet(t, cxDir)
	require.That(t, len(before) == 2 && slices.Contains(before, original.File) && len(files) == 1, before, files)
	raw, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.That(t, strings.Contains(string(raw), "late native followup answer") && strings.Contains(string(raw), "message one") && strings.Contains(string(raw), "queued behind approval") && !strings.Contains(string(raw), "message two"), "wrong frozen input or missing final source response")
	_, got := e.piCalls(t)
	require.That(t, len(got) == 4 && strings.HasSuffix(got[3], "message two") && strings.Contains(got[3], "fixture answer") && e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "create") == 1 && starts(t, e.root) == 2, "wrong return delta or extra native dispatch", got)
	// A native failure must survive unkeyed agent_settled on the return writer.
	h, v = back.Session, back.SelectionVersion
	e.submit(h, e.pi, "resumed", "/fixture-hold", v, "accepted")
	v = e.pick(h, e.cx, v)
	e.submit(h, e.cx, "tail", "dependent on resumed writer", v, "queued")
	e.control(t, e.piControlRef(t), `{"type":"message_end","message":{"role":"assistant","stopReason":"error","content":[]}}`, `{"type":"agent_end"}`, `{"type":"agent_settled"}`)
	e.await(t, "resumed", "failed")
	require.That(t, e.op("tail").State == "queued" && e.w.snapshot(h).Meta.QueuePaused, "resumed Pi failed to pause dependent work")
	e.w.call("session.cancelPending", proto.OperationRef{Session: h, OperationID: "tail"}, nil)
	require.That(t, e.op("tail").State == "cancelled" && e.cxCount(t, "turn/start") == 2, "resumed writer dispatched after failure")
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
	o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "fresh", RouteID: e.pi})
	h := o.Session.Session
	v := e.w.snapshot(h).Meta.SelectionVersion
	e.submit(h, e.pi, "active", "/fixture-hold", v, "accepted")
	e.submit(h, e.pi, "dependent", "must not send", v, "queued")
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
	allow("allow-abort-ack")
	e.w.mustWait(id, nil)
	if !earlyIdle {
		require.That(t, e.op("active").State == "accepted" && e.w.snapshot(h).Meta.Busy, "ACK without independent idle proof settled the turn")
		allow("allow-abort-idle")
	}
	e.await(t, "active", "failed")
	m := e.w.snapshot(h).Meta
	require.That(t, !m.Busy && m.Status == proto.StatusIdle && m.QueuePaused, "aborted turn did not leave an idle, paused session", m)
	rows := liveList(e.w)
	require.That(t, len(rows) == 1 && rows[0].Session == h && rows[0].Status == proto.StatusIdle, "sessions.live still working", rows)
	_, calls := e.piCalls(t)
	require.That(t, e.op("dependent").State == "queued" && slices.Equal(calls, []string{"/fixture-hold"}) && e.cxCount(t, "turn/start") == 0, "unexpected prompt or dependent dispatch after abort", calls)
	require.That(t, commands(t, e.root, "get_commands") == 0, "abort looked up extension commands")
}

func TestMultiBackendQueueStopEdges(t *testing.T) {
	for _, mode := range []string{"failed", "native_aborted", "settled_aborted", "abort", "force_close"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "fresh", RouteID: e.pi})
			h := o.Session.Session
			s := e.w.snapshot(h)
			v, id := s.Meta.SelectionVersion, s.Meta.LogicalID
			e.submitCompleted(t, h, e.pi, "prior", "already confirmed", v)
			prior := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) == 2 && s.Items[1].Text == "Fixture prompt completed" }).Items
			prefix, err := os.ReadFile(o.Session.File)
			require.That(t, err == nil && strings.Contains(string(prefix), "already confirmed") && strings.Contains(string(prefix), "Fixture prompt completed"), "initial native history not confirmed", err)
			e.submit(h, e.pi, "active", "/fixture-hold", v, "accepted")
			ref := e.piControlRef(t)
			v = e.pick(h, e.cx, v)
			e.submit(h, e.cx, "dependent", "must not send", v, "queued")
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
			if mode == "force_close" {
				require.That(t, op.Reason == "interrupted", op)
			} else {
				if !e.w.snapshot(h).Meta.QueuePaused || e.op("dependent").State != "queued" {
					t.Fatal("dependency escaped queue fence", e.op("dependent"))
				}
				e.w.call("session.cancelPending", proto.OperationRef{Session: h, OperationID: "dependent"}, nil)
			}
			e.await(t, "dependent", "cancelled")
			if mode != "force_close" {
				e.w.call("session.close", proto.SessionCloseParams{Session: h, Force: true}, nil)
			}
			e.w.call("session.open", proto.SessionOpenParams{LogicalID: id}, &o)
			cold := e.w.snapshot(o.Session.Session)
			require.That(t, len(cold.Items) >= 2 && cold.Items[0].Text == prior[0].Text && cold.Items[1].Text == prior[1].Text && e.op("prior").State == "completed", "confirmed history changed")
			disk, err := os.ReadFile(o.Session.File)
			require.That(t, err == nil && strings.HasPrefix(string(disk), string(prefix)), "confirmed native prefix changed", err)
			_, calls := e.piCalls(t)
			require.That(t, slices.Equal(calls, []string{"already confirmed", "/fixture-hold"}) && e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0, "extra native dispatch", calls)
		})
	}
}
