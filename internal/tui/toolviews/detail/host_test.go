// Ported from pi-goui internal/extensions/toolrender/detail/host_test.go.

package detail

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/view"
	"strings"
	"testing"
)

func TestUnknownViewLeavesGenericFallbackUntouched(t *testing.T) {
	rows := []string{"original"}
	renderer := New(extensionapi.DetailHost{Rows: &rows})
	details := map[string]any{"unknown": "kept"}
	require.That(t, !renderer.Render("future_extension", view.Item{}, nil, details) && len(rows) == 1 && details["unknown"] == "kept", "unknown view was consumed")
}

func TestIsolatedWorkerSnapshotIdentityAndPrivacy(t *testing.T) {
	item := view.Item{ToolName: "functions.worker", Text: "OTHER_TASK_SECRET", Details: json.RawMessage(`{"kind":"worker-ui","batchId":"b","snapshotAt":42,"controlErrors":[{"message":"OTHER_TASK_SECRET"}],"tasks":[{"index":7,"objective":"chosen","future":"KEPT"},{"index":9,"objective":"other"}]}`)}
	tasks := WorkerTasks(item)
	require.Thatf(t, len(tasks) == 2 && tasks[0].Key == "index:b:7" && tasks[0].Title == "chosen", "unexpected tasks: %+v", tasks)
	require.That(t, tasks[0].Item.Text == "" && !(strings.Contains(string(tasks[0].Item.Details), "OTHER_TASK_SECRET")) && strings.Contains(string(tasks[0].Item.Details), "KEPT"), "snapshot lost unknown fields or leaked another task")
	item.Details = json.RawMessage(`{"kind":"worker-ui","tasks":[{"index":7},{"index":7}]}`)
	for _, task := range WorkerTasks(item) {
		require.That(t, task.Key == "", "ambiguous identity must not offer inspection")
	}
}
