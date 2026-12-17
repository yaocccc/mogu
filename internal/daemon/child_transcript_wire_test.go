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

func TestChildTranscriptBridge(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	for _, method := range []string{"worker.transcript", "audit.transcript"} {
		t.Run(method, func(t *testing.T) {
			// Only expose the second task. Request fields must not override
			// the selected declaration.
			script := `return {id='demo',setup=function(m)
				m.tools.view({driver={'pi'},tool='worker',subsession={rpc='` + method + `'},
					detail={{kind='list',each='details.tasks',row={when={path='.index',eq=1},
						open={subsession={ref='.transcript',index='.index',model='.title'}}}}}})
			end}`
			f := extensionFixture(t, "demo", []byte(script))
			w := f.connect(t)
			i := w.create()
			w.snapshot(i.Session)
			w.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-worker-broken"}, nil)
			tool := workerToolID(t, w, i.Session)
			w.transcriptFails(proto.CodeNotFound, "", proto.WorkerTranscriptParams{Session: i.Session, ID: tMissing})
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
