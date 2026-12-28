package daemon

import (
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestQuietHistoryPages(t *testing.T) {
	h := liveDisplayHandle(t)
	const tool = "private/send_message"
	const text = "[Subagent child · worker]\nprogress"
	h.quiet = quietItems{reports: map[string]bool{"report": true}, tools: []string{tool}}
	h.state.Items = []view.Item{
		{ID: "sent", Role: "user", Text: text, OperationID: "report"},
		{ID: "public", Role: "user", Text: text},
		{ID: "progress", Role: "tool", ToolName: tool, Running: true},
		{ID: "receipt", Role: "tool", ToolName: tool, HasResult: true},
		{ID: "other", Role: "tool", ToolName: "other/send_message"},
		{ID: "error", Role: "tool", ToolName: tool, Error: true, Text: strings.Repeat("e", minHistoryBytes*2/3)},
		{ID: "answer", Role: "assistant", Text: strings.Repeat("a", minHistoryBytes*2/3)},
	}
	h.publish()
	tail := h.snapshot
	w := h.subscribeWindow(&tail, proto.SessionRef{MaxBytes: minHistoryBytes})
	require.That(t, tail.ItemBase == 3 && len(tail.Items) == 1 && tail.Items[0].ID == "answer", tail.ItemBase)
	page := h.historyPage(tail.ItemBase, minHistoryBytes, w)
	var ids []string
	for _, v := range page.Items {
		ids = append(ids, v.ID)
	}
	require.That(t, page.ItemBase == 0 && slices.Equal(ids, []string{"public", "other", "error"}), ids)
	require.That(t, len(h.state.Items) == 7 && page.Items[0].Text == text && page.Items[2].Error)
}

func TestQuietBeforeSteerReceipt(t *testing.T) {
	h := acceptedCodexDisplay(t)
	h.routes.sending = &routeInput{wakeAfter: 1, dispatch: dispatchAwaitReceipt}
	h.quiet.reports = map[string]bool{"report": true}
	w := h.routes.writer
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: driver.UserUpdated,
		ItemID: "cursor", Text: "progress", Display: &driver.DisplayUpdate{}})
	require.That(t, len(h.snapshot.Items) == 0, h.snapshot.Items)
	h.routes.sending = nil
	h.routes.users.byID = map[string]string{"cursor": "report"}
	h.replayDisplay()
	h.publish()
	require.That(t, len(h.state.Items) == 1 && len(h.snapshot.Items) == 0, h.snapshot.Items)
}

func TestQuietRolledOffReport(t *testing.T) {
	var live routeLive
	live.start(nil, 7, false)
	live.current().through = "leaf"
	live.current().initialUser = "report"
	reports := map[string]bool{"report": true}
	live.setFrame(&driver.LiveFrame{MessageCount: 1, Items: []view.Item{
		{ID: "start", Role: "user", MessageIndex: 1},
	}}, 7, reports)
	live.setFrame(&driver.LiveFrame{MessageCount: 3, Items: []view.Item{
		{ID: "answer", Role: "assistant", MessageIndex: 3},
	}}, 7, reports)
	rows := []view.Item{{ID: "one", Role: "user", MessageIndex: 8}, {ID: "two", Role: "user", MessageIndex: 9}}
	live.reconcile(session.ProjectedSpan{History: driver.History{Through: "leaf"}, MessageCount: 3}, 7, rows)
	require.That(t, rows[0].OperationID == "report" && rows[1].OperationID == "", rows)
}
