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
	rows, _ := render.SidebarRowsWithButtons(m.sideChoices().rows(), m.opts.Theme, m.lay.sideW, m.height, ctx)
	if !(l.DaemonRow < l.NewRow && l.NewRow < l.HomeRow && l.HomeRow < l.HistoryStart) {
		t.Fatal(l)
	}
	for y, label := range map[int]string{l.NewRow: "+ New session", l.HomeRow: "⌂ Home", l.HistoryStart: "In progress", l.HistoryStart + 1: "Idle", sessionY(m, 0): "past"} {
		if !strings.Contains(ansi.Strip(rows[y]), label) {
			t.Errorf("row %d: %q", y, ansi.Strip(rows[y]))
		}
	}
	if !strings.HasSuffix(strings.Trim(ansi.Strip(rows[sessionY(m, 0)]), " │"), "12m") {
		t.Fatal(rows)
	}
	start, width := m.sideContent()
	wantShape(t, m, start-1, l.HistoryStart, pointerHand, "section left padding")
	m.sidebarClick(start-1, l.HistoryStart)
	if m.sideChoices().items[0].row.Expanded {
		t.Fatal("did not fold working section")
	}
	search := start + render.SidebarSearchStart(width)
	wantShape(t, m, search, l.DaemonRow, pointerHand, "search")
	ctx, _ = sideLayout(m)
	if ctx.DaemonHover || !ctx.ResumeHover {
		t.Fatal("search hover")
	}
	m.sidebarClick(search, l.DaemonRow)
	if m.findPopup("resume") == nil {
		t.Fatal("search did not open resume")
	}
}

func TestSidebarDraftTargets(t *testing.T) {
	m, _ := wideFixture(t)
	m.newDraft()
	draft := m.cur
	if ctx, _ := sideLayout(m); ctx.Draft || len(m.sidebarSessions()) != 0 {
		t.Fatal("fresh New showed a draft marker or duplicate card")
	}
	typeText(t, m, "unsent")
	m.goHome()
	ctx, l := sideLayout(m)
	rows, _ := render.SidebarRowsWithButtons(nil, m.opts.Theme, m.lay.sideW, m.height, ctx)
	if !strings.Contains(ansi.Strip(rows[l.NewRow]), "●") || len(m.sidebarSessions()) != 0 || !ctx.HomeSelected {
		t.Fatal("Home should show the unsent draft only on New")
	}
	m.setDraftCwd("/other")
	ctx, l = sideLayout(m)
	if !ctx.Draft || len(m.sidebarSessions()) != 0 || m.sideChoices().draft != draft {
		t.Fatal("project change split the New draft")
	}
	m.sidebarClick(3, l.NewRow)
	if m.cur != draft || draft.cwd != "/other" || draft.editor.Value() != "unsent" || m.showDashboard(draft) || m.activeChoice() != sideNew {
		t.Fatal("New did not return to the shared input")
	}
}

func TestSidebarRecentFocusSurvivesOpenChanges(t *testing.T) {
	m, _ := wideFixture(t)
	m.recent = []proto.SessionSummary{{LogicalID: "one"}, {LogicalID: "two"}}
	m.sideFocus, m.choice = true, sessionChoice(m, 1)
	m.updateSideChoices(func() { m.addTab("/work").session = "active" })
	if m.choice != sessionChoice(m, 1) {
		t.Fatal("adding a card changed the selected recent")
	}
	m.updateSideChoices(func() { m.recent = nil })
	if m.choice != sideNew {
		t.Fatal("missing recent should focus New, not another session")
	}
}
