package tui

import (
	"encoding/json"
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
	noRequest(t, d)
	press(t, m, key('y'))
	f := req(t, d)
	var ref proto.LogicalRef
	require.NoError(t, json.Unmarshal(f.Params, &ref))
	require.That(t, f.Method == proto.MethodSessionsHide && ref.LogicalID == "L" && m.byID(x.id) == nil, f)
}

func TestArchiveUnavailable(t *testing.T) {
	m, d := modelFixture(t)
	require.That(t, strings.Contains(m.helpText(), "/archive") && len(m.slashItems(m.cur, "archive")) > 0, "archive command visibility")
	typeText(t, m, "/archive")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil && strings.Contains(m.toast.text, "归档"), m.toast)
	noRequest(t, d)
}

func TestArchiveFromRecentTooltip(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d, current := boundFixture(t)
		m.opts.SidebarRight, m.resize.sidebar = right, minSidebar
		m.setLanguage(i18n.English)
		m.recent = []proto.SessionSummary{{LogicalID: "other", Name: "Old talk", File: "/old.jsonl", Modified: 1}}
		_, layout := sideLayout(m)
		m.update(tea.MouseMotionMsg{X: m.sideX() + 5, Y: layout.HistoryStart})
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
		press(t, m, key('y'))
		f := req(t, d)
		var ref proto.LogicalRef
		require.NoError(t, json.Unmarshal(f.Params, &ref))
		require.That(t, f.Method == proto.MethodSessionsHide && ref.LogicalID == "other" && m.cur == current, f)
	})
}

func TestRecentTooltipActionsStayAligned(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
			m, d, _ := boundFixture(t)
			m.opts.SidebarRight = right
			m.setLanguage(lang)
			title := strings.Repeat("长标题", 10)
			m.recent = []proto.SessionSummary{{LogicalID: "other", File: "/old.jsonl", Name: title}}
			_, layout := sideLayout(m)
			move(m, m.sideX()+5, layout.HistoryStart)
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
			noQueuedRequest(t, d)
		}
	})
}

func TestResumeArchiveTabs(t *testing.T) {
	m, d := modelFixture(t)
	drain(t, m, m.openResume(false))
	expect(t, d, proto.MethodSessionsList, nil)
	p := m.top()
	p.edit.SetValue("find")
	mustContain(t, m, "当前项目", "全部项目", "已归档")
	g := m.lay.popup
	require.That(t, len(g.filters) == 3, g.filters)
	a := g.filters[2]
	x, y := m.lay.mainX+g.x+2+a.x+a.width-1, g.y+1
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
	var scope proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &scope)
	require.That(t, scope.Hidden && scope.Cwd == "" && p.edit.Value() == "find" && p.hidden, scope)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	scope = proto.SessionsListParams{}
	expect(t, d, proto.MethodSessionsList, &scope)
	require.That(t, !scope.Hidden && scope.Cwd == "" && p.scopeAll && !p.hidden, scope)
	m.setLanguage(i18n.English)
	m.update(tea.WindowSizeMsg{Width: 40, Height: 22})
	mustContain(t, m, "Project", "All", "Archived")
	require.That(t, len(m.lay.popup.filters) == 3, "archive tab offscreen in narrow panel")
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
		{name: "busy", remove: true, file: "/a", refusal: &proto.Error{Code: proto.CodeBusy, Message: "busy"}},
		{name: "cannot delete", remove: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			current := m.cur
			row := proto.SessionSummary{LogicalID: "a", Name: "target", File: tc.file, DeleteAll: tc.hint}
			d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
				var params proto.SessionsListParams
				json.Unmarshal(f.Params, &params)
				if params.Hidden {
					return proto.SessionsListResult{Sessions: []proto.SessionSummary{row}}, nil
				}
				return proto.SessionsListResult{}, nil
			})
			d.on(proto.MethodSessionsDelete, func(proto.Frame) (any, *proto.Error) { return nil, tc.refusal })
			drain(t, m, m.resumeScope(true, true))
			expect(t, d, proto.MethodSessionsList, nil)
			p := m.top()
			typeText(t, m, "tar")
			for _, query := range []string{"t", "ta", "tar"} {
				f := req(t, d)
				q, err := decode[proto.SessionsListParams](f.Params)
				require.NoError(t, err)
				require.That(t, f.Method == proto.MethodSessionsList && q.Indexed && q.Hidden && q.Query == query, f.Method, q)
			}
			noQueuedRequest(t, d)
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
				noRequest(t, d)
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
				var del proto.SessionsDeleteParams
				expect(t, d, proto.MethodSessionsDelete, &del)
				require.That(t, del == (proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: tc.hint}), del)
			} else {
				var ref proto.LogicalRef
				expect(t, d, proto.MethodSessionsRestore, &ref)
				require.That(t, ref.LogicalID == row.LogicalID, ref)
			}
			require.That(t, m.top() == p && p.hidden && p.edit.Value() == "tar" && m.cur == current, "action opened a new tab or changed the picker")
			refreshed := false
			for len(d.requests) > 0 {
				f := req(t, d)
				if f.Method == proto.MethodSessionsDirs { // delayed sidebar refresh
					continue
				}
				require.That(t, f.Method == proto.MethodSessionsList, f)
				var q proto.SessionsListParams
				require.NoError(t, json.Unmarshal(f.Params, &q))
				refreshed = refreshed || q.Hidden
			}
			require.That(t, refreshed, "archive was not refreshed")
			if tc.refusal != nil {
				// The global notification must not replace the picker's actions.
				mustContain(t, m, m.toast.text, "^R 恢复   ^D 删除   esc 关闭")
				require.That(t, strings.Count(screen(m), m.toast.text) == 1, "duplicate archive refusal")
				require.That(t, m.toast.level != levelInfo, m.toast)
			}
		})
	}
}

func TestArchivedPickerNoSelectionOrStaleConfirmation(t *testing.T) {
	m, d := modelFixture(t)
	drain(t, m, m.resumeScope(true, true))
	expect(t, d, proto.MethodSessionsList, nil)
	p := m.top()
	press(t, m, key('r', tea.ModCtrl), key(tea.KeyDelete))
	noRequest(t, d)
	m.resumeReady(request{version: p.version}, proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "a", NativeDelete: true}}})
	press(t, m, key(tea.KeyDelete))
	mustContain(t, m, "永久删除")
	m.generation++
	press(t, m, key('y'))
	noRequest(t, d)
}

func TestResumeShortcut(t *testing.T) {
	m, d := modelFixture(t)
	typeText(t, m, "draft")
	press(t, m, key('r', tea.ModCtrl))
	var scope proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &scope)
	require.That(t, m.findPopup("resume") != nil && scope.Cwd == m.opts.Cwd && !scope.Hidden, scope)
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.cur.editor.Value() == "draft", "resume lost the draft")
}

func TestResumeFixedGeometry(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	drain(t, m, m.openResume(false))
	expect(t, d, proto.MethodSessionsList, nil)
	p := m.top()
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
		many[i] = proto.SessionSummary{LogicalID: fmt.Sprint("s", i), Name: fmt.Sprint("Session ", i)}
	}
	m.resumeReady(request{version: p.version}, proto.SessionsListResult{Sessions: many})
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
	drain(t, m, m.paste("Session 7"))
	var search proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &search)
	require.That(t, search.Indexed && search.Query == "Session 7" && len(p.options) == 1 && p.options[0].label == "Session 7", search)
	require.That(t, geom() == loading, "filtering resized the picker")
	require.That(t, strings.TrimSpace(gutter()) == "", gutter())
	drain(t, m, m.selectResumeFilter(p, "archived"))
	expect(t, d, proto.MethodSessionsList, nil)
	require.That(t, geom() == loading, "switching scope resized the picker")
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{}, nil))
	p.edit.SetValue("")
	drain(t, m, m.popupChanged(p))
	mustContain(t, m, "No archived sessions")
	require.That(t, geom() == loading, "empty list resized the picker")

	// Seven rows fit the top rule; eight also fit the bottom rule.
	for _, height := range []int{7, 8} {
		_, g = m.renderPopup(p, 80, height)
		require.That(t, g.editable && g.editY == 3 && g.rows == 1 && g.optionY == 4, g)
	}
}
