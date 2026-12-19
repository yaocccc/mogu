//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestChildTranscriptNoDefaultReader(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	w.snapshot(i.Session)
	w.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-worker-broken"}, nil)
	tool := workerToolID(t, w, i.Session)
	w.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: i.Session, ID: tIncomplete})
	w.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(1)})
	require.That(t, transcriptReads(t, f.root, tIncomplete) == 0, "undeclared recording reached the bridge")
}

func TestChildTranscriptWorkerCardsDoNotReadRecordings(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	f, w, i, tool := startWorkerRecording(t, "/mogu-worker-broken")
	for _, lazy := range []bool{false, true} {
		s := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{
			Session: i.Session, ToolDisplay: true, MaxBytes: 65536, LazyToolDetails: lazy,
		})
		item, ok := toolItem(s.Items, "worker")
		require.That(t, ok && item.ToolID == tool && item.ToolSummary == lazy && (len(item.Details) == 0) == lazy, item)
		d := item.Display
		require.That(t, d != nil && d.GenericDetail && d.Detail == nil && len(d.Blocks) == 1 && len(d.Blocks[0].Rows) == 5, d)
		for _, row := range d.Blocks[0].Rows {
			require.That(t, row.Action != nil && row.Open == nil, row)
		}
	}
	// Count any descriptor, excluding the unrelated session.activity probes.
	require.That(t, transcriptReads(t, f.root, "") == 0, "projecting worker cards triggered a recording read")
}

func TestChildTranscriptBridge(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	for _, method := range []string{"worker.transcript", "audit.transcript", "excluded"} {
		t.Run(method, func(t *testing.T) {
			// Authorization now comes from the transcript's snapshot condition,
			// never a card row or a method supplied by the client.
			rpc, total := method, "5"
			if method == "excluded" {
				rpc, total = "worker.transcript", "2"
			}
			script := `return {id='demo', description="Test", onLoad=function(m)
				m.tools.transcript{driver={'pi'},tool='worker',rpc='` + rpc + `',
					when={path='details.total',eq=` + total + `},
					each='details.tasks',ref='.transcript',index='.index',model='.title'}
			end}`
			f := extensionFixture(t, "demo", []byte(script))
			w := f.connect(t)
			i := w.create()
			w.snapshot(i.Session)
			w.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-worker-broken"}, nil)
			tool := workerToolID(t, w, i.Session)
			if method == "excluded" {
				w.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: i.Session, ID: tMissing})
				w.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(1)})
				require.That(t, transcriptReads(t, f.root, tMissing) == 0 && transcriptReads(t, f.root, tIncomplete) == 0)
				return
			}
			w.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: i.Session, ID: tLive})
			var out proto.WorkerTranscript
			err := w.wait(w.send(proto.MethodSessionWorkerTranscript, map[string]any{
				"session": i.Session, "toolId": tool, "task": 1, "method": "payload.transcript", "rpc": "payload.transcript",
			}), &out)
			if method == "worker.transcript" {
				require.That(t, err == nil && out.ID == tIncomplete && out.Ended && out.Model == "Incomplete recording", out, err)
			} else {
				// The fake Pi only implements worker.transcript.
				require.That(t, err != nil && err.Reason == proto.WorkerTranscriptUnsupported, err)
			}
			log, readErr := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
			require.NoError(t, readErr)
			require.That(t, strings.Contains(string(log), method) && !strings.Contains(string(log), "payload.transcript"))
		})
	}
}
