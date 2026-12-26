//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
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
			require.That(t, s.Meta.Phase == proto.PhaseLive && s.Meta.BindingEpoch == i.BindingEpoch)
			hold := filepath.Join(f.root, "hold-worker-result")
			require.NoError(t, os.WriteFile(hold, nil, 0600))
			t.Cleanup(func() { _ = os.Remove(hold) })
			in := localInput(s.Meta, draft.RouteID, "run-worker", "/mogu-worker")
			in.Thinking = draft.Thinking
			op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, in)
			require.That(t, op.OperationID == in.OperationID && op.LogicalID == i.LogicalID && op.RouteID == in.RouteID &&
				op.Thinking == draft.Thinking && op.State == "accepted", op.State, op.Reason)

			// Open during the run, then follow the same subscription through completion.
			opened := false
			for it := range w.fixtureToolUpdates(s, "worker") {
				if !it.Running && it.HasResult {
					require.That(t, opened, "worker ended before opening its first task")
					require.That(t, strings.Contains(it.Text, "WORKER_BATCH_DONE"), it.Text)
					break
				}
				if opened || it.Display == nil || len(it.Display.Blocks) == 0 || len(it.Display.Blocks[0].Rows) == 0 {
					continue
				}
				require.That(t, it.Running && it.ToolID != "" && it.ToolID != it.ID)
				action := it.Display.Blocks[0].Rows[0].Action
				require.That(t, action != nil)
				page, body := readNamedView(t, w, proto.ToolViewParams{Session: i.Session, BindingEpoch: &s.Meta.BindingEpoch, Item: it.ID, Target: action.ID})
				require.That(t, page.Open.Title == "Port worker cards", page)
				require.That(t, strings.Contains(body, "Port worker cards objective") && !strings.Contains(body, "Verify inspector"), body)
				opened = true
				require.NoError(t, os.Remove(hold))
			}
			w.waitCompleted(t, &op, in.OperationID, 5*time.Second, "worker turn completed")
			_, inputs := (edgeFixture{fixture: f}).piCalls(t)
			require.That(t, len(inputs) == 1 && inputs[0] == in.Text, inputs)
		})
	}
}
