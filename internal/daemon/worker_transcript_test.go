//go:build linux

package daemon_test

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Recording ids of tests/fake_rpc.py.
const (
	tLive       = "00000000-0000-4000-8000-000000000001"
	tDone       = "00000000-0000-4000-8000-000000000002"
	tMissing    = "00000000-0000-4000-8000-000000000003"
	tIncomplete = "00000000-0000-4000-8000-000000000004"
	tSlow       = "00000000-0000-4000-8000-000000000006"
)

func (w *wire) transcript(p proto.WorkerTranscriptParams) (proto.WorkerTranscript, *proto.Error) {
	w.t.Helper()
	var v proto.WorkerTranscript
	e := w.wait(w.send(proto.MethodSessionWorkerTranscript, p), &v)
	return v, e
}

func (w *wire) transcriptFails(code, reason string, p proto.WorkerTranscriptParams) {
	w.t.Helper()
	_, e := w.transcript(p)
	require.Thatf(w.t, e != nil && e.Code == code && e.Reason == reason, "%+v: got %+v, want %s/%s", p, e, code, reason)
}

func task(n int) *int { return &n }

// transcriptReads counts worker.transcript bridge calls for id.
func transcriptReads(t *testing.T, root, id string) int {
	t.Helper()
	f, err := os.Open(filepath.Join(root, "wire.jsonl"))
	require.NoError(t, err)
	defer f.Close()
	n := 0
	s := bufio.NewScanner(f)
	s.Buffer(nil, 16<<20)
	for s.Scan() {
		var r struct {
			Kind    string
			Command struct{ Type, Message string }
		}
		if json.Unmarshal(s.Bytes(), &r) == nil && r.Kind == "command" && r.Command.Type == "prompt" &&
			strings.HasPrefix(r.Command.Message, "/pi-ui-rpc ") && strings.Contains(r.Command.Message, "worker.transcript") && strings.Contains(r.Command.Message, id) {
			n++
		}
	}
	return n
}

// It waits until the session's snapshot declares the Worker item: a prompt's
// reply may arrive before the projection applied the events Pi sent ahead of
// it, and only declared recordings are served.
func workerToolID(t *testing.T, w *wire, session string) string {
	t.Helper()
	s := w.until(session, 5*time.Second, func(s proto.Snapshot) bool {
		// The tasks are declared by the details, which follow the tool start.
		it, ok := toolItem(s.Items, "worker")
		return ok && it.ToolID != "" && len(it.Details) > 0
	})
	it, _ := toolItem(s.Items, "worker")
	return it.ToolID
}

// Only tests expecting recording access install a Pi tool view.
func childRecordingFixture(t *testing.T) fixture {
	t.Helper()
	cfg := recoveryPiConfig(t)
	daemon.EnableWorkerUsageExample(t, &cfg)
	f, _ := recoveryDaemon(t, cfg)
	return f
}

func startWorkerRecording(t *testing.T, prompt string) (fixture, *wire, proto.SessionInfo, string) {
	t.Helper()
	f := childRecordingFixture(t)
	w := f.connect(t)
	i := w.create()
	w.snapshot(i.Session)
	w.turn(i, prompt)
	return f, w, i, workerToolID(t, w, i.Session)
}

func TestWorkerTranscriptResumesAfterReadFailure(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	f, w, i, _ := startWorkerRecording(t, "/mogu-worker")
	ref := proto.WorkerTranscriptParams{Session: i.Session, ID: tLive}
	read := func() proto.WorkerTranscript {
		t.Helper()
		v, err := w.transcript(ref)
		require.That(t, err == nil, err)
		return v
	}
	first := read()
	require.That(t, !first.Ended && len(first.Items) > 0)
	ref.Revision = first.Revision
	gate := filepath.Join(f.root, "fail-worker-read")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	var failed proto.WorkerTranscript
	waitFor(t, 3*time.Second, "failed read", func() bool { failed = read(); return !failed.Unchanged })
	require.That(t, failed.Incomplete && !failed.Ended && failed.Reason == proto.WorkerTranscriptFailed && stringify(failed.Items) == stringify(first.Items))
	require.NoError(t, os.Remove(gate))
	ref.Revision = failed.Revision
	require.That(t, read().Unchanged && transcriptReads(t, f.root, tLive) == 2, "retry ignored backoff")
	var final proto.WorkerTranscript
	waitFor(t, 6*time.Second, "recording recovery", func() bool { final = read(); return final.Ended })
	body := stringify(final.Items)
	require.That(t, !final.Incomplete && final.Reason == "" && final.Revision > failed.Revision && strings.Count(body, "WORKER_CHILD_PROMPT") == 1 && strings.Contains(body, "WORKER_CHILD_DONE"))
}

// A running task's recording grows while it runs, is shared between clients,
// and stays addressable only through the session's own Worker items.
func TestWorkerTranscriptLive(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	f := childRecordingFixture(t)
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	ref := proto.WorkerTranscriptParams{Session: i.Session, ID: tLive}

	// Not declared by any Worker item yet, malformed or ambiguous addresses.
	a.transcriptFails(proto.CodeNotFound, "", ref)
	a.transcriptFails(proto.CodeBadRequest, "", proto.WorkerTranscriptParams{Session: i.Session, ID: "../../etc/passwd"})
	a.transcriptFails(proto.CodeBadRequest, "", proto.WorkerTranscriptParams{Session: i.Session})
	a.transcriptFails(proto.CodeBadRequest, "", proto.WorkerTranscriptParams{Session: i.Session, ID: tLive, ToolID: "x", Task: task(0)})
	a.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: "missing", ID: tLive})

	a.turn(i, "/mogu-worker")
	var last proto.WorkerTranscript
	live := false
	deadline := time.Now().Add(10 * time.Second)
	for !last.Ended {
		require.Thatf(t, !time.Now().After(deadline), "recording never ended: %+v", last)
		v, e := a.transcript(proto.WorkerTranscriptParams{Session: i.Session, ID: tLive, Revision: last.Revision})
		switch {
		case e != nil && e.Code == proto.CodeNotFound: // not declared yet
		case e != nil:
			t.Fatal(e)
		case v.Unchanged:
			require.Thatf(t, v.Revision == last.Revision && v.Items == nil, "unchanged reply: %+v", v)
		default:
			require.Thatf(t, v.Revision > last.Revision && v.ID == tLive, "revision %d after %d", v.Revision, last.Revision)
			last = v
			live = live || v.Busy && !v.Ended && strings.Contains(stringify(v.Items), "WORKER_CHILD_PROMPT")
		}
		time.Sleep(40 * time.Millisecond)
	}
	all := stringify(last.Items)
	require.Thatf(t, live && !last.Busy && last.Status == "completed" && !last.Incomplete && last.Model == "test/fixture-worker", "live=%v final=%+v", live, last)
	for _, want := range []string{"WORKER_CHILD_PROMPT 1", "WORKER_CHILD_THINKING", "WORKER_CHILD_READING", "WORKER_CHILD_TOOL_OUTPUT", "WORKER_CHILD_DONE 1"} {
		require.Thatf(t, strings.Contains(all, want), "missing %s in %s", want, all)
	}
	// The fork's inherited branch is context, not the task's conversation.
	require.Thatf(t, !strings.Contains(all, "INHERITED_") && last.Items[0].Role == "user", "inherited history shown: %s", all)
	// Unchanged for the holder; the full recording for another client.
	if v, e := a.transcript(proto.WorkerTranscriptParams{Session: i.Session, ID: tLive, Revision: last.Revision}); e != nil || !v.Unchanged || v.Items != nil || !v.Ended || v.Busy {
		t.Fatalf("unchanged: %+v %v", v, e)
	}
	b.transcriptFails(proto.CodeUnavailable, "binding_changed", ref)
	b.snapshot(i.Session)
	if v, e := b.transcript(ref); e != nil || v.Revision != last.Revision || stringify(v.Items) != all {
		t.Fatalf("second client: %+v %v", v, e)
	}

	// Addressed by tool item and task index; both clients ask at once and
	// share one read.
	tool := workerToolID(t, a, i.Session)
	byTask := proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(1)}
	ida, idb := a.send(proto.MethodSessionWorkerTranscript, byTask), b.send(proto.MethodSessionWorkerTranscript, proto.WorkerTranscriptParams{Session: i.Session, ID: tDone})
	var va, vb proto.WorkerTranscript
	a.mustWait(ida, &va)
	b.mustWait(idb, &vb)
	require.Thatf(t, va.ID == tDone && va.Ended && va.Revision == vb.Revision &&
		strings.Contains(stringify(va.Items), "WORKER_CHILD_DONE 2"), "by task: %+v / %+v", va, vb)
	n := transcriptReads(t, f.root, tDone)
	require.Thatf(t, n == 1, "%d reads of a shared, finished recording", n)
	a.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(7)})
	a.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: i.Session, ToolID: "other", Task: task(0)})
}

// Release the fake's slow reply only after the event it must race with.
func holdTranscriptReply(t *testing.T, f fixture) func() {
	t.Helper()
	gate := filepath.Join(f.root, "hold-transcript")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	return func() { require.NoError(t, os.Remove(gate)) }
}

// Unreadable recordings have machine-readable reasons; a late bridge reply
// is never shown as a notice; a stopped session starts no Pi.
func TestWorkerTranscriptUnavailable(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	defer daemon.SetSubsessionTranscriptTimeout(300 * time.Millisecond)()
	f, a, i, tool := startWorkerRecording(t, "/mogu-worker-broken")
	at := func(n int) proto.WorkerTranscriptParams {
		return proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(n)}
	}
	a.events = nil
	a.transcriptFails(proto.CodeUnavailable, proto.WorkerTranscriptMissing, at(0))
	a.transcriptFails(proto.CodeUnavailable, proto.WorkerTranscriptMissing, proto.WorkerTranscriptParams{Session: i.Session, ID: tMissing})
	a.transcriptFails(proto.CodeUnavailable, proto.WorkerTranscriptNotRecorded, at(2))
	a.transcriptFails(proto.CodeUnavailable, proto.WorkerTranscriptInvalid, at(3))
	v, e := a.transcript(at(1))
	require.Thatf(t, e == nil && v.ID == tIncomplete && v.Ended && v.Incomplete && v.Status == "failed" && v.Error == "WORKER_CHILD_CRASHED" && !(v.Busy) && strings.Contains(stringify(v.Items), "WORKER_CHILD_READING"), "incomplete: %+v %v", v, e)

	release := holdTranscriptReply(t, f)
	start := time.Now()
	a.transcriptFails(proto.CodeUnavailable, proto.WorkerTranscriptFailed, at(4))
	d := time.Since(start)
	release()
	require.Thatf(t, d <= 900*time.Millisecond, "timeout took %v", d)
	// fake_rpc logs events after flushing stdout. Only then enqueue a
	// same-stream marker, so the actor must consume the late reply first.
	waitFor(t, 3*time.Second, "late transcript reply emitted", func() bool {
		for _, row := range edgeRows(t, filepath.Join(f.root, "wire.jsonl")) {
			event, _ := row["event"].(map[string]any)
			msg, _ := event["message"].(string)
			if strings.HasPrefix(msg, "pi-ui:rpc:v1:") && strings.Contains(msg, tSlow) {
				return true
			}
		}
		return false
	})
	f.control(t, i, `{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"after-reply"}`)
	a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Statuses["fence"] == "after-reply"
	})
	for _, ev := range a.events {
		require.Thatf(t, ev.Event != proto.EventSessionNotify, "bridge reply leaked as a notice: %s", ev.Data)
	}
	require.That(t, transcriptReads(t, f.root, tSlow) == 1, "slow recording read more than once")

	// A session without a running Pi only answers not_live and starts none.
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	n := starts(t, f.root)
	a.transcriptFails(proto.CodeUnavailable, proto.WorkerTranscriptNotLive, at(1))
	a.transcriptFails(proto.CodeUnavailable, proto.WorkerTranscriptNotLive, at(2))
	time.Sleep(100 * time.Millisecond)
	require.That(t, starts(t, f.root) == n && a.snapshot(i.Session).Meta.Phase != proto.PhaseLive, "reading a recording started Pi")
}

// Without the extension bridge the reader is unsupported.
func TestWorkerTranscriptUnsupported(t *testing.T) {
	for _, mode := range []string{"", "unavailable"} {
		t.Run("bridge="+mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_BRIDGE", mode)
			_, a, i, _ := startWorkerRecording(t, "/mogu-worker-broken") // the recording is declared
			a.transcriptFails(proto.CodeUnavailable, proto.WorkerTranscriptUnsupported, proto.WorkerTranscriptParams{Session: i.Session, ID: tIncomplete})
		})
	}
}
