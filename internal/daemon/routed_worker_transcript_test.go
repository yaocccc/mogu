//go:build linux

package daemon_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func workerReaders(t *testing.T) (fixture, *wire, *wire, proto.SessionInfo) {
	t.Helper()
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("MOGU_TEST_DIR", root)
	agent := filepath.Join(root, "agent")
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	f, _ := recoveryDaemon(t, daemon.Config{Token: "secret", Cwd: root, AgentDir: agent, StateDir: filepath.Join(root, "state"), Pi: bin, NoPlanUsage: true})
	old, w := f.connect(t), recoveryPeer(t, f)
	i := old.create()
	var opened proto.SessionOpened
	w.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &opened)
	return f, old, w, opened.Session
}

func TestMultiBackendWorkerReadBinding(t *testing.T) {
	f, old, w, i := workerReaders(t)
	meta := w.snapshot(i.Session).Meta
	old.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-worker"}, nil)
	tool := workerToolID(t, w, i.Session)
	var models proto.ModelsResult
	w.call(proto.MethodSessionModels, proto.SessionRef{Session: i.Session}, &models)
	var pick proto.SelectionResult
	for _, route := range models.Routes {
		if route.Model == "fixture-second" {
			w.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: i.Session, RouteID: route.RouteID, Thinking: "high", ExpectedSelectionVersion: &meta.SelectionVersion}, &pick)
		}
	}
	require.That(t, pick.SelectionVersion != 0, "fixture did not offer second route and high before switching")
	ref := proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(1), BindingEpoch: &meta.BindingEpoch}
	old.transcriptFails(proto.CodeUnavailable, "logical_session_required", ref)
	v, err := w.transcript(ref)
	require.Thatf(t, err == nil && strings.Contains(stringify(v.Items), "WORKER_CHILD_DONE 2"), "current routed reader: %v: %+v", err, v)
	stale := meta.BindingEpoch + 1
	bad := ref
	bad.BindingEpoch = &stale
	w.transcriptFails(proto.CodeUnavailable, "binding_changed", bad)
	bad = ref
	bad.ToolID = "bogus"
	w.transcriptFails(proto.CodeNotFound, "", bad)
	w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: i.Session}, nil)
	w.transcriptFails(proto.CodeUnavailable, "binding_changed", ref)
	w.snapshot(i.Session)
	// Simulate another native member being attached while the handle still
	// has this recording cached. Neither handle nor revision authorizes a read.
	index, e := catalog.Open(filepath.Join(f.root, "state"))
	require.NoError(t, e)
	defer index.Close()
	if e = index.Claim(t.Context(), i.LogicalID, "other", driver.Metadata{Key: driver.NativeKey{Kind: "fake", Namespace: "other", ID: "x", Discriminator: "x"}, CWD: f.root}); e != nil {
		t.Fatal(e)
	}
	ref.Revision = v.Revision
	w.transcriptFails(proto.CodeUnavailable, "logical_session_required", ref)
	if n := transcriptReads(t, f.root, tDone); n != 1 {
		t.Fatalf("native bridge reads %d, want 1", n)
	}
}

// Admission is not a capability token: recheck before returning a delayed
// native reply, even when the same process is still running.
func TestMultiBackendWorkerLateRead(t *testing.T) {
	t.Setenv("MOGU_TEST_TRANSCRIPT_DELAY", "0.5")
	f, old, w, i := workerReaders(t)
	epoch := w.snapshot(i.Session).Meta.BindingEpoch
	old.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-worker-broken"}, nil)
	workerToolID(t, w, i.Session)
	id := w.send(proto.MethodSessionWorkerTranscript, proto.WorkerTranscriptParams{Session: i.Session, ID: tSlow, BindingEpoch: &epoch})
	waitFor(t, 2*time.Second, "native read", func() bool { return transcriptReads(t, f.root, tSlow) == 1 })
	w.call(proto.MethodSessionsHide, proto.SessionsRenameParams{LogicalID: i.LogicalID}, nil)
	var body proto.WorkerTranscript
	if err := w.wait(id, &body); err == nil || err.Reason != "logical_session_required" || len(body.Items) != 0 {
		t.Fatalf("late reply: %+v %v", body, err)
	}
}

func TestMultiBackendWorkerReadReopened(t *testing.T) {
	f, old, w, i := workerReaders(t)
	before := w.snapshot(i.Session).Meta.BindingEpoch
	old.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-worker"}, nil)
	tool := workerToolID(t, w, i.Session)
	ref := proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(1)}
	if v, e := w.transcript(ref); e != nil || v.ID != tDone {
		t.Fatalf("initial read %v %v", v, e)
	}
	old.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	old.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "reopen same Pi"}, nil)
	after := w.snapshot(i.Session).Meta.BindingEpoch
	require.That(t, before != after, "writer reopened without a new epoch")
	w.transcriptFails(proto.CodeUnavailable, "binding_changed", ref)
	ref.BindingEpoch = &before
	w.transcriptFails(proto.CodeUnavailable, "binding_changed", ref)
	// Even echoing the new epoch cannot authorize an item recovered from disk.
	ref.BindingEpoch = &after
	w.transcriptFails(proto.CodeNotFound, "", ref)
	if n := transcriptReads(t, f.root, tDone); n != 1 {
		t.Fatalf("old tool reached replacement bridge: %d", n)
	}
}

func TestMultiBackendFixtureColdForkMetadata(t *testing.T) {
	f, old, w, i := workerReaders(t)
	old.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-fork"}, nil)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var rows proto.SessionsListResult
		w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root, Refresh: true}, &rows)
		for _, r := range rows.Sessions {
			if strings.HasSuffix(r.File, "-FORKED_CHILD.jsonl") && r.ParentLogicalID == i.LogicalID {
				require.Thatf(t, r.FirstMessage == "" && r.Session == "" && starts(t, f.root) == 1, "enumeration loaded child: %+v", r)
				var child proto.SessionOpened
				w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: r.LogicalID}, &child)
				if child.Session.Name != "FORKED_CHILD" || child.Session.ParentLogicalID != i.LogicalID || starts(t, f.root) != 1 {
					t.Fatalf("cold open did not confirm native metadata: %+v", child.Session)
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("cold child lacks verified parent or its named locator")
}
