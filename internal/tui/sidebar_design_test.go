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
	m, _ := wideFixture(t)
	m.setLanguage("en")
	m.addTab("/work").session = "active"
	m.recent = []proto.SessionSummary{{LogicalID: "session1", Name: "past", Modified: time.Now().Add(-12 * time.Minute).UnixMilli()}}
	ctx, l := sideLayout(m)
	rows := render.SidebarRows(m.sessionRows(m.sideChoices(), l), m.opts.Theme, m.lay.sideW, m.height, ctx)
	if !(l.HomeRow < l.OpenHeader && l.OpenHeader < l.OpenStart && l.OpenStart+render.SidebarSessionRows <= l.HistoryHeader && l.HistoryHeader < l.HistoryStart) {
		t.Fatal(l)
	}
	for y, want := range map[int][]string{l.OpenHeader: {"Open", "1"}, l.HistoryHeader: {"Recents", "Ctrl+R"}, l.HistoryStart: {"past", "12m"}} {
		row := ansi.Strip(rows[y])
		if !strings.HasSuffix(strings.Trim(row, " │"), want[1]) || !strings.Contains(row, want[0]) {
			t.Errorf("row %d: %q", y, row)
		}
	}
	m.sidebarClick(m.sideX()+3, l.HistoryHeader)
	if m.findPopup("resume") == nil {
		t.Fatal("Recents did not open resume search")
	}
}

func TestSidebarDraftTargets(t *testing.T) {
	m, _ := wideFixture(t)
	m.newDraft()
	draft := m.cur
	if len(m.sideChoices().open) != 0 {
		t.Fatal("duplicate New draft")
	}
	typeText(t, m, "unsent")
	m.goHome()
	ctx, l := sideLayout(m)
	rows := render.SidebarRows(nil, m.opts.Theme, m.lay.sideW, m.height, ctx)
	if !strings.Contains(ansi.Strip(rows[l.NewRow]), "●") || ctx.OpenCount != 0 || !ctx.HomeSelected {
		t.Fatal("Home should show the unsent draft only on New")
	}
	m.setDraftCwd("/other")
	ctx, l = sideLayout(m)
	if ctx.Draft || ctx.OpenCount != 1 || m.sideChoices().open[0] != draft {
		t.Fatal("project change lost or misattributed the draft")
	}
	m.sidebarClick(m.sideX()+3, l.OpenStart)
	if m.cur != draft || draft.editor.Value() != "unsent" || m.showDashboard(draft) || m.activeChoice() != sideOpen {
		t.Fatal("card did not return to the other project's input")
	}
}

func TestSidebarRecentFocusSurvivesOpenChanges(t *testing.T) {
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
