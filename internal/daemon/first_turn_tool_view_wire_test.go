//go:build linux

package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestToolViewLiveWorkerOnFirstSubmit(t *testing.T) {
	// Context mode starts fake Pi with no messages; the default history binds the draft at open.
	for _, tc := range []struct{ name, context, creation string }{
		{"empty", "1", "creating"},
		{"prefilled", "0", "bound"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MOGU_TEST_BRIDGE", "worker")
			t.Setenv("MOGU_TEST_CONTEXT", tc.context)
			cfg := recoveryPiConfig(t)
			writeTransferModels(t, cfg.BackendConfigs[0].Root, 128000)
			daemon.EnableWorkerUsageExample(t, &cfg)
			f, _ := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			models := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, nil)
			require.That(t, len(models.Routes) == 1)
			draft := proto.SessionNewParams{Cwd: f.root, CreationID: "create-worker", RouteID: models.Routes[0].RouteID}
			i := callResult[proto.SessionOpened](w, proto.MethodSessionNew, draft).Session
			creation := callResult[proto.OperationStatus](w, proto.MethodOperationsGet, proto.OperationRef{OperationID: draft.CreationID})
			require.That(t, i.LogicalID != "" && creation.LogicalID == i.LogicalID && creation.State == tc.creation, creation.State)
			w.events = nil
			s := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{
				Session: i.Session, MaxBytes: 64 << 10, LazyToolDetails: true, ToolDisplay: true,
			})
			require.That(t, (len(s.Items) == 0) == (tc.context == "1"), len(s.Items))
			require.That(t, s.Meta.Phase == proto.PhaseLive && s.Meta.BindingEpoch == i.BindingEpoch && i.SelectedRoute == draft.RouteID)
			in := localInput(s.Meta, i.SelectedRoute, "run-worker", "/mogu-worker")
			in.Thinking = i.SelectedThinking
			op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, in)
			require.That(t, op.OperationID == in.OperationID && op.LogicalID == i.LogicalID && op.RouteID == in.RouteID &&
				op.SelectionVersion == s.Meta.SelectionVersion && op.State == "accepted", op.State, op.Reason)

			// Open during the run, then follow the same subscription through completion.
			q := proto.WorkerTranscriptParams{Session: i.Session, BindingEpoch: &s.Meta.BindingEpoch}
			for it := range w.fixtureToolUpdates(s, "worker") {
				if !it.Running && it.HasResult {
					break
				}
				if q.Revision != 0 || it.Display == nil || len(it.Display.Blocks) == 0 || len(it.Display.Blocks[0].Rows) == 0 {
					continue
				}
				require.That(t, it.Running, "worker ended before opening its first task")
				action := it.Display.Blocks[0].Rows[0].Action
				require.That(t, action != nil && it.ToolID != "" && it.ToolID != it.ID)
				page, _ := readNamedView(t, w, proto.ToolViewParams{Session: i.Session, BindingEpoch: &s.Meta.BindingEpoch, Item: it.ID, Target: action.ID})
				ref := page.Transcript
				require.That(t, ref != nil && ref.Kind == "subsession" && ref.Task == 0)
				require.That(t, transcriptReads(t, f.root, "") == 0, "named view read a recording")
				q.ToolID, q.Task = it.ToolID, &ref.Task
				stale := q
				stale.BindingEpoch = new(s.Meta.BindingEpoch - 1)
				w.transcriptFails(proto.CodeUnavailable, "binding_changed", stale)
				require.That(t, transcriptReads(t, f.root, "") == 0, "stale epoch reached the bridge")
				out, err := w.transcript(q)
				reads := transcriptReads(t, f.root, "")
				require.That(t, countTransferPrompt(t, f.root, in.Text) == 1)
				if err != nil {
					t.Fatalf("live session.workerTranscript: %s/%s; epoch=%d tool=%s task=%d bridge reads=%d",
						err.Code, err.Reason, s.Meta.BindingEpoch, it.ToolID, ref.Task, reads)
				}
				require.That(t, reads == 1 && out.ID == tLive && out.Revision != 0 && out.Busy && !out.Ended &&
					strings.Contains(stringify(out.Items), "WORKER_CHILD_PROMPT 1"), reads, out.Busy, out.Ended)
				q.Revision = out.Revision
			}
			require.That(t, q.Revision != 0, "missing live worker target")
			var final proto.WorkerTranscript
			waitFor(t, 3*time.Second, "new worker transcript revision", func() bool {
				out, err := w.transcript(q)
				if err != nil {
					t.Fatalf("final session.workerTranscript: %s/%s", err.Code, err.Reason)
				}
				if out.Unchanged {
					require.That(t, out.ID == tLive && out.Revision == q.Revision, out.ID, out.Revision)
					return false
				}
				final = out
				return true
			})
			body := stringify(final.Items)
			require.That(t, final.ID == tLive && final.Revision > q.Revision && final.Ended && !final.Busy &&
				strings.Count(body, "WORKER_CHILD_PROMPT 1") == 1 && strings.Contains(body, "WORKER_CHILD_DONE 1"), final.ID, final.Revision, final.Ended)
			require.That(t, transcriptReads(t, f.root, tLive) == 2 && countTransferPrompt(t, f.root, in.Text) == 1)
		})
	}
}
