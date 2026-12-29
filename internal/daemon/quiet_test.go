package daemon

import (
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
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

func TestQuietHistoricalTool(t *testing.T) {
	h := liveDisplayHandle(t)
	h.quiet.tools = []string{"delegate"}
	h.state.Items = []view.Item{
		{ID: "old", Role: "tool", ToolName: "delegate"},
		{ID: "current", Role: "tool", ToolName: "delegate"},
	}
	h.routes.stableN = 1
	h.publish()
	require.That(t, len(h.snapshot.Items) == 1 && h.snapshot.Items[0].ID == "old", h.snapshot.Items)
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
	h.routes.acceptedDebt = &acceptedDebt{
		op: catalog.Operation{ID: "report"}, writer: w, key: w.Source().Key, epoch: w.Source().Epoch, mode: liveReceipt,
		receipt: driver.Receipt{State: driver.Accepted, TurnID: "t"},
	}
	h.replayDisplay()
	h.publish()
	require.That(t, len(h.snapshot.Items) == 0, "unpaired steer exposed before receipt retry", h.snapshot.Items)
	h.routes.acceptedDebt = nil
	h.routes.users.byID = map[string]string{"cursor": "report"}
	h.replayDisplay()
	h.publish()
	require.That(t, len(h.state.Items) == 1 && len(h.snapshot.Items) == 0, h.snapshot.Items)
}

// There are two user rows on each side, but the first live row is
// an internal steer and the second is a preview that was never persisted.
func TestQuietMissingAndExtraEcho(t *testing.T) {
	var live routeLive
	live.start(nil, 0, false)
	live.current().through = "leaf"
	live.setFrame(&driver.LiveFrame{MessageCount: 2,
		UserEchoes: map[string]string{"b": "private", "c": ""},
		Items: []view.Item{
			{ID: "report", Role: "user", MessageIndex: 1, Text: "same", OperationID: "private"},
			{ID: "preview", Role: "user", MessageIndex: 2, Text: "same"},
		},
	}, 0, map[string]bool{"private": true})
	rows := []view.Item{
		{ID: "first", Role: "user", MessageIndex: 1, Text: "same"},
		{ID: "second", Role: "user", MessageIndex: 2, Text: "same"},
	}
	live.reconcile(session.ProjectedSpan{
		History: driver.History{Through: "leaf"}, MessageCount: 2, Items: rows,
		UserEchoes: map[string]string{"first": "a", "second": "b"},
	}, 0, rows)
	require.That(t, rows[0].OperationID == "" && rows[1].OperationID == "private", rows)
}

func TestQuietAmbiguousEcho(t *testing.T) {
	var live routeLive
	live.start(nil, 0, false)
	live.current().through = "leaf"
	reports := map[string]bool{"report": true}
	private := view.Item{ID: "steer", Role: "user", OperationID: "report", MessageIndex: 1}
	live.setFrame(&driver.LiveFrame{MessageCount: 1, UserEchoes: map[string]string{"echo": "report"},
		Items: []view.Item{private}}, 0, reports)
	// A second echo with the same native identity invalidates the first.
	// Only the public input turned up in the persisted interval.
	live.setFrame(&driver.LiveFrame{MessageCount: 2, UserEchoes: map[string]string{"echo": ""},
		Items: []view.Item{private, {ID: "input", Role: "user", MessageIndex: 2}}}, 0, reports)
	rows := []view.Item{{ID: "public", Role: "user", MessageIndex: 1}}
	live.reconcile(session.ProjectedSpan{History: driver.History{Through: "leaf"}, MessageCount: 1,
		UserEchoes: map[string]string{"public": "echo"}}, 0, rows)
	require.That(t, rows[0].OperationID == "", rows)
}

func TestQuietRetryIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, first, second, want string
		ended                     bool
	}{
		{"unique echo", "report", "", "report", false},
		{"conflicting retry", "report", "user", "", false},
		{"conflicting first attempt", "user", "report", "", false},
		{"previous run without a leaf", "report", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := liveDisplayHandle(t)
			h.quiet.reports = map[string]bool{"report": true}
			tailAccept(h)
			start := func(turn, op string) {
				e := tailStart(h, turn)
				if op != "" {
					e.Kind = driver.UserUpdated
					e.Live = &driver.LiveFrame{MessageCount: 1, UserEchoes: map[string]string{"echo": op},
						Items: []view.Item{{ID: "u", Role: "user", MessageIndex: 1, OperationID: op}}}
					h.displayUpdate(h.routes.writer, e)
				}
			}
			start("first", tc.first)
			if tc.ended {
				tailEnd(h, "", driver.TurnCompleted)
			}
			start("second", tc.second)
			tailEnd(h, "leaf", driver.TurnCompleted)
			rows := []view.Item{{ID: "saved", Role: "user", MessageIndex: 1}}
			h.routes.stream.live.reconcile(session.ProjectedSpan{History: driver.History{Through: "leaf"}, MessageCount: 1,
				UserEchoes: map[string]string{"saved": "echo"}}, 0, rows)
			require.That(t, rows[0].OperationID == tc.want, rows)
		})
	}
}

func TestQuietRolledOffReport(t *testing.T) {
	var live routeLive
	live.start(nil, 7, false)
	live.current().through = "leaf"
	reports := map[string]bool{"report": true}
	live.setFrame(&driver.LiveFrame{MessageCount: 1, UserEchoes: map[string]string{"echo": "report"}, Items: []view.Item{
		{ID: "start", Role: "user", OperationID: "report", MessageIndex: 1},
	}}, 7, reports)
	live.setFrame(&driver.LiveFrame{MessageCount: 3, Items: []view.Item{
		{ID: "answer", Role: "assistant", MessageIndex: 3},
	}}, 7, reports)
	rows := []view.Item{{ID: "one", Role: "user", MessageIndex: 8}, {ID: "two", Role: "user", MessageIndex: 9}}
	live.reconcile(session.ProjectedSpan{History: driver.History{Through: "leaf"}, MessageCount: 3, UserEchoes: map[string]string{"one": "echo"}}, 7, rows)
	require.That(t, rows[0].OperationID == "report" && rows[1].OperationID == "", rows)
}
