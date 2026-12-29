package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestArchiveCommand(t *testing.T) {
	m, d, x := boundFixture(t)
	x.snapshot.Meta.NativeDelete, x.snapshot.Meta.DeleteAll = true, "all-members"
	x.file = "/sessions/active.jsonl"
	typeText(t, m, "/archive")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "归档会话", "保留原生历史", "/resume")
	noQueuedRequest(t, d)
	press(t, m, key('y'))
	wantHide(t, d, "L")
	require.That(t, m.byID(x.id) == nil, "archived tab is still open")
	sub := nextParams[proto.SessionRef](t, d, proto.MethodSessionUnsubscribe)
	require.That(t, sub.Session == "h", sub)
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true})
}

func TestArchiveUnavailable(t *testing.T) {
	m, d := modelFixture(t)
	require.That(t, strings.Contains(m.helpText(), "/archive") && len(m.slashItems(m.cur, "archive")) > 0, "archive command visibility")
	typeText(t, m, "/archive")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil && strings.Contains(m.toast.text, "归档"), m.toast)
	noQueuedRequest(t, d)
}

func TestArchiveFromRecentTooltip(t *testing.T) {
	m, d, current := boundFixture(t)
	m.resize.sidebar = minSidebar
	m.setLanguage(i18n.English)
	m.recent = []proto.SessionSummary{{LogicalID: "other", Title: "Old talk", File: "/old.jsonl", Modified: 1}}
	m.update(tea.MouseMotionMsg{X: 5, Y: historyY(m, "other")})
	box, ok := m.sidebarTooltipBox()
	a, del := box.actions()
	require.That(t, ok && a.w > 0 && a.x > box.x && a.x+a.w+1 == del.x && del.x+del.w == box.x+box.width-2, box, a, del)
	mustNotContain(t, m, " Archive ", " Delete ")
	x := a.x + a.w - 1
	m.update(tea.MouseMotionMsg{X: x, Y: a.y})
	mustContain(t, m, " Archive Delete ")
	line := strings.Split(screen(m), "\n")[a.y]
	require.That(t, ansi.StringWidth(line) == m.width && ansi.Cut(line, a.x, a.x+a.w) == "Archive", line)
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: a.y, Button: tea.MouseLeft}))
	mustContain(t, m, "Archive session", "Old talk")
	noQueuedRequest(t, d)
	press(t, m, key('y'))
	wantHide(t, d, "other")
	require.That(t, m.cur == current, "archive switched tabs")
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"L"}})
}

func TestRecentTooltipActionsStayAligned(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
		m, d, _ := boundFixture(t)
		m.setLanguage(lang)
		title := strings.Repeat("长标题", 10)
		m.recent = []proto.SessionSummary{{LogicalID: "other", File: "/old.jsonl", Title: title}}
		move(m, 5, historyY(m, "other"))
		box, ok := m.sidebarTooltipBox()
		a, del := box.actions()
		require.That(t, ok && a.w > 0 && a.x+a.w+1 == del.x)
		readTitle := func(rows []string) string {
			var text strings.Builder
			for y := a.y; y < box.y+box.height-1; y++ {
				right := box.x + box.width - 2
				if y == a.y {
					right = a.x - 1
				}
				part := strings.TrimSpace(ansi.Cut(ansi.Strip(rows[y]), box.x+2, right))
				if part == "" {
					break
				}
				text.WriteString(part)
			}
			return text.String()
		}
		require.That(t, readTitle(strings.Split(screen(m), "\n")) == title)
		for _, x := range []int{a.x - 1, a.x, a.x + a.w - 1, del.x - 1, del.x, del.x + del.w - 1} {
			move(m, x, a.y)
			rows := strings.Split(m.View().Content, "\n")
			require.That(t, readTitle(rows) == title, "action covered part of title")
			row := rows[a.y]
			pair := ansi.Cut(ansi.Strip(row), a.x-1, del.x+del.w+1)
			require.That(t, pair == lang.Text(" Archive Delete ", " 归档 删除 ") && ansi.StringWidth(row) == m.width, pair, row)
			color := func(r hitRect) string {
				if r.contains(x, a.y) {
					return m.opts.Theme.Text
				}
				return m.opts.Theme.Muted
			}
			require.That(t, strings.Contains(row, paint(box.archiveLabel, color(a))+" "+paint(box.deleteLabel, color(del))), row)
		}
		move(m, del.x-1, del.y)
		require.That(t, m.pointerShapeAt(del.x-1, del.y) != pointerHand)
		cmd, handled := m.tooltipClick(del.x-1, del.y)
		require.That(t, handled && cmd == nil && m.top() == nil, "gap triggered a session action")
		move(m, del.x, del.y)
		drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: del.x, Y: del.y}))
		mustContain(t, m, lang.Text("Delete session", "删除会话"))
		expect(t, d, proto.MethodSessionsDeletePreview, nil)
		noQueuedRequest(t, d)
	}
}

func TestResumeArchiveTabs(t *testing.T) {
	m, d := modelFixture(t)
	typeText(t, m, "draft")
	press(t, m, key('r', tea.ModCtrl))
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd})
	p := m.findPopup("resume")
	require.That(t, p != nil, "Ctrl+R did not open the picker")
	p.edit.SetValue("find")
	mustContain(t, m, "当前项目", "全部项目", "已归档")
	g := m.lay.popup
	require.That(t, len(g.filters) == 3, g.filters)
	a := g.filters[2]
	x, y := m.lay.mainX+g.x+2+a.x+a.width-1, g.y+1
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
	wantPages(t, d, proto.SessionsListParams{Hidden: true, Query: "find"})
	require.That(t, p.edit.Value() == "find" && p.hidden)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	wantPages(t, d, proto.SessionsListParams{Query: "find"})
	require.That(t, p.scopeAll && !p.hidden)
	m.setLanguage(i18n.English)
	m.update(tea.WindowSizeMsg{Width: 40, Height: 22})
	mustContain(t, m, "Project", "All", "Archived")
	require.That(t, len(m.lay.popup.filters) == 3, "archive tab offscreen in narrow panel")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.top() == nil && m.cur.editor.Value() == "draft", "resume lost the draft")
	noQueuedRequest(t, d)
}

// A hide must target the logical session alone, never a native file,
// archived deletion, forced deletion, or a delete-all confirmation.
func wantHide(t *testing.T, d *fakeDaemon, id string) {
	t.Helper()
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsHide)
	require.That(t, got == (proto.SessionsDeleteParams{LogicalID: id}), got)
}

func archivedRow(row proto.SessionSummary) handler {
	return func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if q.Hidden {
			return proto.SessionsListResult{Sessions: []proto.SessionSummary{row}}, nil
		}
		return proto.SessionsListResult{}, nil
	}
}

func TestArchivedPickerActions(t *testing.T) {
	for _, tc := range []struct {
		name, file, hint string
		width            int // mouse cases: 0 keeps the full help row
		mouse, remove    bool
		refusal          *proto.Error
	}{
		{name: "restore shortcut"},
		{name: "restore click", mouse: true},
		{name: "restore click narrow", mouse: true, width: 34},
		{name: "restore click tiny", mouse: true, width: 24},
		{name: "delete click", remove: true, mouse: true, file: "/a"},
		{name: "delete click narrow", remove: true, mouse: true, file: "/a", width: 34},
		{name: "delete click tiny", remove: true, mouse: true, file: "/a", width: 24},
		{name: "delete all", remove: true, hint: "members"},
		{name: "referenced", remove: true, hint: "members", refusal: &proto.Error{Code: proto.CodeUnavailable, Reason: "delete_referenced"}},
		{name: "unknown", remove: true, hint: "members", refusal: &proto.Error{Code: proto.CodeUnavailable, Reason: "delete_unknown"}},
		{name: "busy", remove: true, file: "/a", refusal: &proto.Error{Code: proto.CodeBusy, Message: "busy"}},
		{name: "cannot delete", remove: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			current := m.cur
			row := proto.SessionSummary{LogicalID: "a", Title: "target", File: tc.file, DeleteAll: tc.hint}
			d.on(proto.MethodSessionsList, archivedRow(row))
			d.on(proto.MethodSessionsDelete, fixedReply(nil, tc.refusal))
			drain(t, m, m.resumeScope(true, true))
			wantPages(t, d, proto.SessionsListParams{Hidden: true})
			p := m.top()
			resumeInput(t, m, key('t'), key('a'), key('r'))
			filtered := proto.SessionsListParams{Hidden: true, Query: "tar"}
			wantPages(t, d, proto.SessionsListParams{Hidden: true, Query: "t"}, proto.SessionsListParams{Hidden: true, Query: "ta"}, filtered)
			// Same help row as the other scopes; no separate action buttons.
			mustContain(t, m, "⏎ 恢复并打开   tab 范围   ^R 恢复   ^D 删除   esc 关闭")
			mustNotContain(t, m, "Ctrl+", "[^R")
			if tc.mouse {
				if tc.width != 0 {
					m.update(tea.WindowSizeMsg{Width: tc.width, Height: 22})
					mustNotContain(t, m, "esc 关闭")
					compact := "^R   ^D"
					if tc.width > 30 {
						compact = "^R 恢复   ^D 删除"
					}
					mustContain(t, m, compact)
				}
				g := m.lay.popup
				require.Thatf(t, g.restore.w > 0 && g.remove.w > 0, "no hit areas: %+v %+v", g.restore, g.remove)
				hit := g.restore
				if tc.remove {
					hit = g.remove
				}
				// The hit area covers exactly the rendered entry.
				x := m.lay.mainX + g.x + hit.x
				label := ansi.Strip(ansi.Cut(strings.Split(m.View().Content, "\n")[g.y+hit.y], x, x+hit.w))
				require.Thatf(t, strings.HasPrefix(label, "^"), "hit %+v covers %q", hit, label)
				require.Thatf(t, strings.Contains(label, "^R") != tc.remove, "wrong entry %q", label)
				drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + g.x + hit.x + 1, Y: g.y + hit.y, Button: tea.MouseLeft}))
			} else if tc.remove {
				press(t, m, key('d', tea.ModCtrl))
			} else {
				press(t, m, key('r', tea.ModCtrl))
			}
			if tc.remove {
				if tc.file != "" || tc.hint != "" {
					expect(t, d, proto.MethodSessionsDeletePreview, nil)
				}
				noQueuedRequest(t, d)
				if tc.file == "" && tc.hint == "" {
					mustContain(t, m, "不支持永久删除")
					require.That(t, m.top() == p, "unexpected archive fallback")
					return
				}
				mustContain(t, m, "永久删除", "target")
				if tc.hint != "" {
					mustContain(t, m, "原生会话", "子线程")
					require.That(t, strings.Contains(m.top().message, "此操作不可撤销"), m.top().message)
				}
				press(t, m, key('y'))
				del := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
				require.That(t, del == (proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: tc.hint}), del)
			} else {
				ref := nextParams[proto.LogicalRef](t, d, proto.MethodSessionsRestore)
				require.That(t, ref.LogicalID == row.LogicalID, ref)
			}
			require.That(t, m.top() == p && p.hidden && p.edit.Value() == "tar" && m.cur == current, "action opened a new tab or changed the picker")
			notice := m.toast.text
			switch {
			case tc.refusal == nil:
				wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, filtered)
			case tc.refusal.Reason == "delete_unknown":
				wantRefresh(t, d, filtered)
				notice = "删除结果未知" // The full notice wraps across lines.
				mustContain(t, m, "先检查原生历史", "勿直接重试", "本会话仍无法写入", "任务结束后", "重启 mogud")
			case tc.refusal.Code == proto.CodeBusy:
				wantRefresh(t, d, filtered)
			default:
				wantPages(t, d, filtered)
			}
			if tc.refusal != nil {
				// The global notification must not replace the picker's actions.
				mustContain(t, m, notice, "^R 恢复   ^D 删除   esc 关闭")
				require.That(t, strings.Count(screen(m), notice) == 1, "duplicate archive refusal")
				require.That(t, m.toast.level != levelInfo, m.toast)
			}
		})
	}
}

func TestArchivedPickerNoSelectionOrStaleConfirmation(t *testing.T) {
	m, d := modelFixture(t)
	drain(t, m, m.resumeScope(true, true))
	wantPages(t, d, proto.SessionsListParams{Hidden: true})
	p := m.top()
	press(t, m, key('r', tea.ModCtrl), key(tea.KeyDelete))
	noQueuedRequest(t, d)
	m.resumeReady(request{version: p.version}, proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "a", NativeDelete: true}}})
	press(t, m, key(tea.KeyDelete))
	expect(t, d, proto.MethodSessionsDeletePreview, nil)
	mustContain(t, m, "永久删除")
	m.generation++
	press(t, m, key('y'))
	noQueuedRequest(t, d)
}

func TestResumeFixedGeometry(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	p := openProjectResume(t, m, d)
	type box struct{ x, y, w, h, editY int }
	geom := func() box {
		screen(m)
		g := m.lay.popup
		return box{g.x, g.y, g.w, g.h, g.editY}
	}
	loading := geom()
	g := m.lay.popup
	rows := strings.Split(screen(m), "\n")
	require.That(t, g.editX == 2 && g.editY == 3 && g.editW == g.w-4 && g.optionY == 5 && g.rows == 8, g)
	require.That(t, strings.Contains(rows[g.y+1], "Current project") && strings.Contains(rows[g.y+3], "Search titles or directories…"), rows)
	require.That(t, strings.Contains(rows[g.y+4], "│"+strings.Repeat(" ", g.w-2)+"│"), rows[g.y+4])
	require.That(t, g.optionY+g.rows == g.h-3, "extra row before the footer rule")
	for _, y := range []int{2, g.h - 3} {
		require.That(t, strings.Contains(ansi.Strip(rows[g.y+y]), strings.Repeat("─", g.w-4)), rows[g.y+y])
	}
	many := make([]proto.SessionSummary, 30)
	for i := range many {
		many[i] = proto.SessionSummary{LogicalID: fmt.Sprint("s", i), Title: fmt.Sprint("Session ", i)}
	}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Total: len(many), Sessions: many}, nil))
	drain(t, m, m.refreshResume())
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd})
	mustContain(t, m, "Session 6", "Session 7")
	require.That(t, geom() == loading, "long list resized the picker")
	mustNotContain(t, m, "1-8/30")
	gutter := func() string {
		rows, box := m.renderPopup(p, 80, 30)
		var marks strings.Builder
		for _, row := range rows[box.optionY : box.optionY+box.rows] {
			marks.WriteString(ansi.Strip(ansi.Cut(row, box.w-2, box.w-1)))
		}
		return marks.String()
	}
	require.That(t, gutter() == "┃┃││││││", gutter())
	p.moveTo(m, len(many)-1)
	require.That(t, gutter() == "││││││┃┃", gutter())
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Total: 1, Sessions: many[7:8]}, nil))
	resumeInput(t, m, tea.PasteMsg{Content: "Session 7"})
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Query: "Session 7"})
	require.That(t, len(p.options) == 1 && p.options[0].label == "Session 7", p.options)
	mustContain(t, m, "▎ Session 7")
	mustNotContain(t, m, "Session 6", "Session 29")
	require.That(t, geom() == loading, "filtering resized the picker")
	require.That(t, strings.TrimSpace(gutter()) == "", gutter())
	drain(t, m, m.selectResumeFilter(p, "archived"))
	wantPages(t, d, proto.SessionsListParams{Hidden: true, Query: "Session 7"})
	require.That(t, geom() == loading, "switching scope resized the picker")
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{}, nil))
	p.edit.SetValue("")
	msg := debounced[resumeSearch](t, func() tea.Cmd { return m.popupChanged(p) })
	drain(t, m, m.update(msg))
	wantPages(t, d, proto.SessionsListParams{Hidden: true})
	mustContain(t, m, "No archived sessions")
	require.That(t, geom() == loading, "empty list resized the picker")

	// Seven rows fit the top rule; eight also fit the bottom rule.
	for _, height := range []int{7, 8} {
		_, g = m.renderPopup(p, 80, height)
		require.That(t, g.editable && g.editY == 3 && g.rows == 1 && g.optionY == 4, g)
	}
}
