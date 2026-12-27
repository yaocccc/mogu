package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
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
	for y, label := range map[int]string{l.NewRow: "+ New session", l.HomeRow: "⌂ Home", l.HistoryStart: "In progress", l.HistoryStart + 2: "Idle", sessionY(m, 0): "past"} {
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

func TestSidebarStatusGap(t *testing.T) {
	m, _ := wideFixture(t)
	m.setLanguage("en")
	m.running = []proto.SessionInfo{{Session: "live", LogicalID: "a", Name: "Active", Status: proto.StatusWorking}}
	m.sideFocus, m.choice = true, sideList
	screen(m)
	for _, gap := range []int{2, 1} {
		ctx, s, l := m.sidebarLayout(m.height)
		rows, _ := render.SidebarRowsWithButtons(s.rows(), m.opts.Theme, m.lay.sideW, m.height, ctx)
		y := l.HistoryStart + gap
		if strings.Trim(ansi.Strip(rows[y]), " │") != "" || !strings.HasPrefix(ansi.Strip(rows[y+1]), " Idle") {
			t.Fatalf("expected one empty row before Idle: %q", ansi.Strip(strings.Join(rows[l.HistoryStart:y+2], "\n")))
		}
		if choice, _ := m.sideHit(s, l, 3, y); choice != -1 {
			t.Fatal("gap has a mouse target")
		}
		m.choice = sideList + gap - 1
		m.sidebarKey("down")
		if m.choice != sideList+gap+1 {
			t.Fatal("down missed Idle")
		}
		m.sidebarKey("up")
		if m.choice != sideList+gap-1 {
			t.Fatal("up missed last working row")
		}
		m.sidebarClick(3, y+1)
		if m.side.folded["idle"] != (gap == 2) {
			t.Fatal("Idle click missed")
		}
		m.sidebarClick(3, l.HistoryStart)
	}
}

func TestSidebarStatusGapScroll(t *testing.T) {
	m, _ := wideFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 24})
	for i := range 9 {
		id := "live" + itoa(i)
		m.running = append(m.running, proto.SessionInfo{LogicalID: id, Session: id, Status: proto.StatusWorking})
	}
	m.mergeRecent(nil, request{}, recentPage(0, "second"))
	m.recentPages.expanded = true
	m.sideFocus, m.choice = true, sideList
	_, l := sideLayout(m)
	m.sidebarKey("pagedown")
	if m.choice != sideList+11 {
		t.Fatal("page down should skip the spacer and focus Idle")
	}
	m.choice = sideList
	m.sidebarWheel(l.HistoryStart, 10)
	ctx, s, l := m.sidebarLayout(m.height)
	y := l.HistoryStart + 1
	if choice, _ := m.sideHit(s, l, 3, y); m.choice != sideList+11 || choice != m.choice || ctx.FocusRow != y+1 {
		t.Fatalf("wheel focus and hit disagree: choice=%d hit=%d layout=%+v", m.choice, choice, l)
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
