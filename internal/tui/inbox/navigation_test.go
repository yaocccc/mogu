package inbox_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func TestInboxNavigation(t *testing.T) {
	sessions := []render.SessionRow{{Project: "mogu"}}
	for _, height := range []int{8, 12, 24, 30} {
		ctx := render.SidebarContext{ProjectCwd: "/mogu", OpenCount: len(sessions), History: []string{"recent"}}
		before := render.SidebarGeometry(height, ctx)
		ctx.InboxLabel = "Inbox"
		l := render.SidebarGeometry(height, ctx)
		rows, _ := render.SidebarRowsWithButtons(sessions, config.Theme{}, 32, height, ctx)
		if l.InboxRow != l.HomeRow+1 || !strings.Contains(rows[l.InboxRow], "Inbox") {
			t.Fatalf("height %d: expected Inbox below Home: %+v", height, l)
		}
		if !l.HomeHit(l.HomeRow) || l.HomeHit(l.InboxRow) || !l.InboxHit(l.InboxRow) || l.InboxHit(l.HomeRow) || l.InboxHit(l.OpenStart) {
			t.Fatalf("height %d: incorrect navigation hits: %+v", height, l)
		}
		if l.InboxRow >= l.OpenStart || l.OpenCount != 1 || l.OpenStart+render.SidebarSessionRows > l.UsageRow || height >= 24 && l.OpenStart != before.OpenStart {
			t.Fatalf("height %d: expected compact navigation and intact card: %+v", height, l)
		}
	}
}
