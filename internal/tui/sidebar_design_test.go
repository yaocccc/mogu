package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func TestSidebarDesign(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	m.setLanguage("en")
	m.addTab("/work").session = "active"
	m.recent = []proto.SessionSummary{{LogicalID: "session1", Name: "past", Modified: time.Now().Add(-12 * time.Minute).UnixMilli()}}
	ctx, l := sideLayout(m)
	rows, _ := render.SidebarRowsWithButtons(m.sessionRows(m.sideChoices(), l), m.opts.Theme, m.lay.sideW, m.height, ctx)
	if !(l.NewRow < l.HomeRow && l.HomeRow < l.OpenHeader && l.OpenHeader < l.OpenStart && l.OpenStart+render.SidebarSessionRows <= l.HistoryHeader && l.HistoryHeader < l.HistoryStart) {
		t.Fatal(l)
	}
	for y, label := range map[int]string{l.HistoryStart: "past", l.NewRow: "+ New session", l.HomeRow: "⌂ Home", l.OpenHeader: "Active", l.HistoryHeader: "Recents"} {
		if !strings.Contains(ansi.Strip(rows[y]), label) {
			t.Errorf("row %d: %q", y, ansi.Strip(rows[y]))
		}
	}
	if strings.Trim(ansi.Strip(rows[l.OpenHeader]), " │") != "Active" || strings.Contains(rows[l.HistoryHeader], "(") || !strings.HasSuffix(strings.Trim(ansi.Strip(rows[l.HistoryHeader]), " │"), "^R") || !strings.HasSuffix(strings.Trim(ansi.Strip(rows[l.HistoryStart]), " │"), "12m") {
		t.Fatal(rows[l.HistoryHeader], rows[l.HistoryStart])
	}
	start, _ := m.sideContent()
	current := m.cur
	wantShape(t, m, start-1, l.OpenHeader, pointerText, "Active is not clickable")
	ctx, _ = sideLayout(m)
	if !ctx.OpenHover || ctx.ResumeHover {
		t.Fatal("Active hover not set independently")
	}
	if m.sidebarClick(start-1, l.OpenHeader) != nil || m.cur != current || m.top() != nil {
		t.Fatal("Active header triggered a click")
	}
	wantShape(t, m, start-1, l.HistoryHeader, pointerHand, "Recents left padding")
	m.sidebarClick(start-1, l.HistoryHeader)
	if m.findPopup("resume") == nil {
		t.Fatal("Recents did not open resume search")
	}
}

func TestSidebarDraftTargets(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	m.newDraft()
	draft := m.cur
	if ctx, _ := sideLayout(m); ctx.Draft || len(m.sideChoices().open) != 0 {
		t.Fatal("fresh New showed a draft marker or duplicate card")
	}
	typeText(t, m, "unsent")
	m.goHome()
	ctx, l := sideLayout(m)
	rows, _ := render.SidebarRowsWithButtons(nil, m.opts.Theme, m.lay.sideW, m.height, ctx)
	if !strings.Contains(ansi.Strip(rows[l.NewRow]), "●") || ctx.OpenCount != 0 || !ctx.HomeSelected {
		t.Fatal("Home should show the unsent draft only on New")
	}
	m.setDraftCwd("/other")
	ctx, l = sideLayout(m)
	if !ctx.Draft || ctx.OpenCount != 0 || m.sideChoices().draft != draft {
		t.Fatal("project change split the New draft")
	}
	m.sidebarClick(3, l.NewRow)
	if m.cur != draft || draft.cwd != "/other" || draft.editor.Value() != "unsent" || m.showDashboard(draft) || m.activeChoice() != sideNew {
		t.Fatal("New did not return to the shared input")
	}
}

func TestSidebarRecentFocusSurvivesOpenChanges(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	m.recent = []proto.SessionSummary{{LogicalID: "one"}, {LogicalID: "two"}}
	m.sideFocus, m.choice = true, m.sideChoices().recentStart()+1
	m.updateSideChoices(func() { m.addTab("/work").session = "active" })
	s := m.sideChoices()
	if m.choice != s.recentStart()+1 {
		t.Fatal("adding a card changed the selected recent")
	}
	m.updateSideChoices(func() { m.recent = nil })
	if m.choice != sideNew {
		t.Fatal("missing recent should focus New, not another session")
	}
}
