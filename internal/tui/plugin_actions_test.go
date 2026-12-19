package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func actionCard(prefix string, n int) view.PluginCard {
	c := view.PluginCard{ID: "todo.tasks", Title: "Todo", Text: "legacy list",
		Actions: []view.PluginAction{{ID: "old", Label: "Legacy", Text: "ignored"}}}
	var rows []view.DisplayRow
	for i := 1; i <= n; i++ {
		rows = append(rows, view.DisplayRow{Key: fmt.Sprint(i), Spans: []view.PluginSpan{{Text: fmt.Sprintf("#%d 中文 <task>", i)}}, Action: &view.DisplayAction{ID: fmt.Sprintf("%s%d", prefix, i), Label: "Done"}})
	}
	c.Blocks = []view.DisplayBlock{{Kind: "list", Key: "items", Rows: rows}}
	return c
}

func drawnAction(t *testing.T, m *Model, id string) render.PluginButton {
	t.Helper()
	rows := strings.Split(ansi.Strip(m.View().Content), "\n")
	for _, b := range m.lay.pluginButtons {
		if b.ActionID != id {
			continue
		}
		require.Thatf(t, ansi.Cut(rows[b.Y], b.X, b.X+b.Width) == "[Done]", "bad target %+v on %q", b, rows[b.Y])
		require.That(t, m.pointerShapeAt(b.X+1, b.Y) == pointerHand)
		_, ok := m.pluginButtonAt(b.X-1, b.Y)
		require.That(t, !ok, "clicked padding")
		return b
	}
	t.Fatalf("button %q missing: %v\n%s", id, m.lay.pluginButtons, strings.Join(rows, "\n"))
	return render.PluginButton{}
}

func TestPluginBlocksWithoutActions(t *testing.T) {
	m, d := wideFixture(t)
	hideAllDashboardWidgets(m)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}, PluginSidebar: []view.PluginCard{actionCard("side", 1)}})
	card := actionCard("dash", 1)
	card.Blocks = append(card.Blocks, view.DisplayBlock{Kind: "button", Action: &view.DisplayAction{ID: "child", Label: "Read report"}})
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{card}}
	dash, side := drawnAction(t, m, "dash1"), drawnAction(t, m, "side1")
	m.info.Features = []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeatureToolViews}
	for _, b := range []render.PluginButton{dash, side} {
		drain(t, m, pressAt(m, b.X+1, b.Y))
		drain(t, m, releaseAt(m, b.X+1, b.Y))
	}
	noQueuedRequest(t, d)
	mustContain(t, m, "#1 中文 <task>", "Read report")
	mustNotContain(t, m, "[Done]", "[Read report]")
	require.That(t, len(m.lay.pluginButtons) == 0)
	m.info.Features = append(m.info.Features, proto.FeaturePluginActions)
	drawnAction(t, m, "dash1")
	drawnAction(t, m, "side1")
	noQueuedRequest(t, d)
}

func TestPluginButtons(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		hideAllDashboardWidgets(m)
		m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginActions}, PluginSidebar: []view.PluginCard{actionCard("s", 8)}})
		m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{actionCard("d", 2)}}
		mustContain(t, m, "legacy list")
		mustNotContain(t, m, "[Done]", "[Legacy]")
		m.info.Features = append(m.info.Features, proto.FeaturePluginBlocks)
		mustContain(t, m, "#1 中文 <task>", "[Done]")
		mustNotContain(t, m, "legacy list")
		d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) {
			return proto.PluginRunResult{Notify: "Done", Editor: "draft from plugin"}, nil
		})
		click := func(id string) {
			b := drawnAction(t, m, id)
			mouse := tea.Mouse{X: b.X + 1, Y: b.Y, Button: tea.MouseLeft}
			cmd := m.click(mouse)
			require.That(t, cmd != nil && m.click(mouse) == nil, "pending click repeated")
			drain(t, m, cmd)
			f := req(t, d)
			var q proto.PluginActParams
			require.NoError(t, json.Unmarshal(f.Params, &q))
			require.That(t, f.Method == proto.MethodPluginsAct && q.Blocks && q.ActionID == id && q.CardID == "todo.tasks", f)
		}
		m.cur.editor.SetValue("preserve me")
		click("d1")
		require.That(t, m.cur.editor.Value() == "preserve me" && m.cur.session == "")
		m.cur.editor.SetValue("")
		click("s1")
		require.That(t, m.cur.editor.Value() == "draft from plugin" && m.cur.session == "")
		_, l := sideLayout(m)
		m.sidebarWheel(l.PluginStart, 10)
		click("s8")
		screen(m)
		b := drawnAction(t, m, "s8")
		m.info.PluginSidebar = nil
		require.That(t, m.clickPluginButton(b) == nil, "stale button accepted")
		noQueuedRequest(t, d)
	})
}

func TestPluginActionScrolledAndNarrow(t *testing.T) {
	m, _ := wideFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}})
	c := actionCard("dash", 8)
	c.Blocks[0].Rows[0].Spans[0].Text = "\x1b]0;bad\x07" + strings.Repeat("长行", 23)
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{c}}
	for w := 1; w <= 110; w++ {
		doc := m.dashboardDoc(m.cur, w, 25)
		for _, row := range doc.Rows {
			require.Thatf(t, ansi.StringWidth(row) <= w && !strings.Contains(row, "bad"), "width %d: %q", w, row)
		}
	}
	for _, w := range []int{45, 100, 168, 245} {
		m.update(tea.WindowSizeMsg{Width: w, Height: 26})
		m.cur.dashOffset = 10000
		b := drawnAction(t, m, "dash8")
		m.lay.toast = popupGeom{x: b.X - m.lay.mainX, y: b.Y, w: b.Width, h: 1, active: true}
		_, ok := m.pluginButtonAt(b.X, b.Y)
		require.That(t, !ok)
	}
}

func TestPluginActionWorkspace(t *testing.T) {
	m, chat := wideFixture(t)
	remote, url := newFakeDaemon(t)
	c, err := client.Dial(t.Context(), url, switchCredential)
	require.NoError(t, err)
	defer c.Close()
	remote.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{Editor: "foreign text"}, nil })
	m.workspace = &daemonScope{key: url, url: url, info: proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}, PluginSidebar: []view.PluginCard{actionCard("side", 1)}}}
	m.parked[url] = m.workspace
	m.watches[url] = &daemonWatch{conn: c, online: true}
	b := drawnAction(t, m, "side1")
	drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: b.X, Y: b.Y}))
	require.That(t, req(t, remote).Method == proto.MethodPluginsAct && m.cur.editor.Value() == "" && m.workspace.key == url)
	m.watches[url].online = false
	require.That(t, m.clickPluginButton(b) == nil)
	noQueuedRequest(t, chat)
	noQueuedRequest(t, remote)
}

func checklistCard() view.PluginCard {
	return view.PluginCard{ID: "todo.tasks", Title: "TODO", Text: "fallback", Blocks: []view.DisplayBlock{{Kind: "list", Key: "tasks", Rows: []view.DisplayRow{
		{Key: "first", Spans: []view.PluginSpan{{Text: "Find the input"}}, Checked: new(true)},
		{Key: "second", Spans: []view.PluginSpan{{Text: "Bind Escape"}}, Checked: new(true)},
		{Key: "third", Spans: []view.PluginSpan{{Text: "Check the change"}}, Action: &view.DisplayAction{ID: "third", Label: "Mark complete"}, Checked: new(false)},
	}}}}
}

func deleteControl(id string) view.DisplayAction {
	return view.DisplayAction{ID: id, Label: "Delete task", Icon: "delete"}
}

func TestPluginChecklistSidebar(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		card := checklistCard()
		m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}, PluginSidebar: []view.PluginCard{card}})
		d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{}, nil })
		_, layout := sideLayout(m)
		require.That(t, layout.PluginCount == 3 && layout.PluginTotal == 3 && layout.PluginStart+3 == layout.UsageRow-1, layout)
		mustContain(t, m, "✓ Find the input", "✓ Bind Escape", "☐ Check the change")
		mustNotContain(t, m, "TODO", "[Done]", "#1", "[Mark complete]", "[Completed]")
		rows := strings.Split(m.View().Content, "\n")
		x, width := m.sideContent()
		for i, mark := range []string{"✓", "✓", "☐"} {
			row := rows[layout.PluginStart+i]
			require.That(t, ansi.Cut(ansi.Strip(row), x, x+3) == " "+mark+" ", row)
			require.That(t, strings.Contains(row, "\x1b[9m") == (i < 2) && strings.Contains(row, "\x1b[29m") == (i < 2), row)
		}
		checkX := x + 1
		top := layout.PluginStart
		click := func(x, y int) tea.Cmd { return m.click(tea.Mouse{Button: tea.MouseLeft, X: x, Y: y}) }
		require.That(t, click(x+3, top) == nil && m.pointerShapeAt(checkX, top) != pointerHand)
		for _, col := range []int{x, checkX, x + width - 1} {
			require.That(t, m.pointerShapeAt(col, top+2) == pointerHand, col)
		}
		move(m, checkX, top+2)
		mustContain(t, m, "☐ Check the change")
		m.cur.editor.SetValue("private draft")
		drain(t, m, click(checkX, top+2))
		var action proto.PluginActParams
		f := req(t, d)
		require.NoError(t, json.Unmarshal(f.Params, &action))
		require.That(t, f.Method == proto.MethodPluginsAct && action.ActionID == "third" && action.CardID == "todo.tasks")
		// Even between replacement and redraw an old target cannot run again.
		card.Blocks[0].Rows[2].Checked, card.Blocks[0].Rows[2].Action = new(true), nil
		require.That(t, click(checkX, top+2) == nil)
		mustContain(t, m, "✓ Check the change")
		require.That(t, len(m.lay.pluginButtons) == 0 && m.cur.editor.Value() == "private draft")
		card.Blocks[0].Rows = card.Blocks[0].Rows[2:]
		m.info.PluginSidebar = []view.PluginCard{card}
		_, single := sideLayout(m)
		require.That(t, single.PluginTotal == 1 && single.PluginCount == 1)
		mustContain(t, m, "✓ Check the change")
		m.info.PluginSidebar = nil
		_, empty := sideLayout(m)
		require.That(t, empty.PluginCount == 0)
		noQueuedRequest(t, d)
	})
}

func TestPluginChecklistReopen(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		hideAllDashboardWidgets(m)
		publish := func(open int) {
			card := func(prefix string) view.PluginCard {
				c := checklistCard()
				for i := range c.Blocks[0].Rows {
					done := i >= open && i < 2
					c.Blocks[0].Rows[i].Action = &view.DisplayAction{ID: fmt.Sprintf("%s-%d-%t", prefix, i, done), Label: "Toggle"}
					c.Blocks[0].Rows[i].Checked = new(done)
				}
				return c
			}
			m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}, PluginSidebar: []view.PluginCard{card("side")}})
			m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{card("home")}}
		}
		publish(0)
		d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{}, nil })
		m.cur.editor.SetValue("draft")
		mustContain(t, m, "✓ Find the input", "2/3")
		// Click the check mark in the sidebar and the task text on the Dashboard.
		for i, id := range []string{"side-0-true", "home-1-true"} {
			var target render.PluginButton
			for _, b := range m.lay.pluginButtons {
				if b.ActionID == id {
					target = b
					break
				}
			}
			x, y := target.X+4, target.Y
			if i == 0 {
				x = target.X + 1
				require.That(t, ansi.Cut(strings.Split(screen(m), "\n")[y], x, x+1) == "✓")
			}
			require.That(t, target.Width > 4 && m.pointerShapeAt(target.X, y) == pointerHand && m.pointerShapeAt(target.X+4, y) == pointerHand, id, target)
			move(m, x, y)
			row := strings.Split(m.View().Content, "\n")[y]
			require.That(t, strings.Contains(ansi.Strip(row), "✓ "+checklistCard().Blocks[0].Rows[i].Spans[0].Text) && strings.Contains(row, "\x1b[9m"), row)
			mouse := tea.Mouse{Button: tea.MouseLeft, X: x, Y: y}
			cmd := m.click(mouse)
			require.That(t, cmd != nil && m.click(mouse) == nil)
			drain(t, m, cmd)
			var action proto.PluginActParams
			expect(t, d, proto.MethodPluginsAct, &action)
			require.That(t, action.ActionID == id && action.CardID == "todo.tasks")
			publish(i + 1)
			require.That(t, m.clickPluginButton(target) == nil)
			mustContain(t, m, "☐ "+checklistCard().Blocks[0].Rows[i].Spans[0].Text, fmt.Sprintf("%d/3", 1-i))
		}
		mustNotContain(t, m, "✓ Find the input", "✓ Bind Escape")
		require.That(t, m.cur.editor.Value() == "draft")
		noQueuedRequest(t, d)
	})
}

func TestPluginChecklistDelete(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		hideAllDashboardWidgets(m)
		card := func(prefix string) view.PluginCard {
			c := checklistCard()
			c.Blocks[0].Rows[0].Action = &view.DisplayAction{ID: "first", Label: "Reopen"}
			c.Blocks[0].Rows[2].Spans[0].Text = strings.Repeat("长任务", 15)
			for i := range c.Blocks[0].Rows {
				a := &c.Blocks[0].Rows[i]
				if a.Action != nil {
					a.Action.ID = prefix + a.Key
				}
				a.Actions = []view.DisplayAction{deleteControl("delete-" + prefix + a.Key)}
			}
			return c
		}
		side, home := card("side-"), card("home-")
		m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}, PluginSidebar: []view.PluginCard{side}})
		m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{home}}
		d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{}, nil })
		m.cur.editor.SetValue("keep draft")
		for _, id := range []string{"side-first", "side-third", "home-first", "home-third"} {
			move(m, m.lay.mainX+1, 0)
			mustNotContain(t, m, "✗")
			var row render.PluginButton
			count := 0
			for _, b := range m.lay.pluginButtons {
				if b.ActionID == id {
					row = b // exercise the last visible line of a wrapped task
					count++
				}
				require.That(t, b.ActionID != "delete-"+id, "invisible delete target")
			}
			require.That(t, count > 0 && (id != "home-third" || count > 1), id, m.lay.pluginButtons)
			x, y := row.X+row.Width-1, row.Y
			_, hit := m.pluginButtonAt(x+1, y)
			require.That(t, !hit, "right padding was active before hover")
			move(m, row.X, y)
			hovered := screen(m)
			require.That(t, strings.Count(hovered, "✗") == 1 && ansi.Cut(strings.Split(hovered, "\n")[y], x-1, x+2) == " ✗ ", id, hovered)
			move(m, x+1, y)
			require.That(t, screen(m) == hovered && m.pointerShapeAt(x+1, y) != pointerHand, id)
			_, hit = m.pluginButtonAt(x+1, y)
			require.That(t, !hit, "right padding was active on hover")
			move(m, x, y)
			require.That(t, screen(m) == hovered && m.pointerShapeAt(x, y) == pointerHand, id)
			del, ok := m.pluginButtonAt(x, y)
			require.That(t, ok && del.Width == 1 && del.ActionID == "delete-"+id, del)
			check, ok := m.pluginButtonAt(x-1, y)
			require.That(t, ok && check.ActionID == id, check)
			mouse := tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}
			cmd := m.click(mouse)
			require.That(t, cmd != nil && m.click(mouse) == nil && m.clickPluginButton(check) == nil)
			drain(t, m, cmd)
			var q proto.PluginActParams
			expect(t, d, proto.MethodPluginsAct, &q)
			require.That(t, q.CardID == "todo.tasks" && q.ActionID == del.ActionID && m.cur.editor.Value() == "keep draft", q)
			for _, c := range []view.PluginCard{side, home} {
				for i := range c.Blocks[0].Rows {
					if c.Blocks[0].Rows[i].Action != nil && c.Blocks[0].Rows[i].Action.ID == id {
						c.Blocks[0].Rows[i].Actions[0].ID = "new-" + id
					}
				}
			}
			require.That(t, m.clickPluginButton(del) == nil, "stale delete accepted")
		}
		noQueuedRequest(t, d)
	})
}

func TestPluginChecklistDashboardAndScroll(t *testing.T) {
	m, d := wideFixture(t)
	hideAllDashboardWidgets(m)
	c := checklistCard()
	c.Blocks[0].Rows[2].Spans[0].Text = strings.Repeat("长任务", 14)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}})
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{c}}
	d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{}, nil })
	for w := 1; w <= 100; w++ {
		doc := m.dashboardDoc(m.cur, w, 32)
		for _, row := range doc.Rows {
			require.Thatf(t, ansi.StringWidth(row) <= w, "width %d: %q", w, row)
		}
	}
	mustContain(t, m, "☑ TODO", "2/3", "✓ Find the input", "☐ 长任务")
	mustNotContain(t, m, "Export", "Markdown", "#1", "[Done]")
	require.That(t, len(m.lay.pluginButtons) > 1, "wrapped line should be interactive")
	end := m.lay.pluginButtons[len(m.lay.pluginButtons)-1]
	drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: end.X + 3, Y: end.Y}))
	var action proto.PluginActParams
	expect(t, d, proto.MethodPluginsAct, &action)
	require.That(t, action.ActionID == "third")
	m.dash.data = nil
	for i := 4; i <= 8; i++ {
		c.Blocks[0].Rows = append(c.Blocks[0].Rows, view.DisplayRow{Key: fmt.Sprint(i), Action: &view.DisplayAction{ID: fmt.Sprintf("row%d", i), Label: "Complete"}, Actions: []view.DisplayAction{deleteControl(fmt.Sprintf("del%d", i))}, Spans: []view.PluginSpan{{Text: "next"}}, Checked: new(false)})
	}
	m.info.PluginSidebar = []view.PluginCard{c}
	_, l := sideLayout(m)
	require.That(t, l.PluginTotal == 8 && l.PluginCount == 6)
	m.sidebarWheel(l.PluginStart, 3)
	_, l = sideLayout(m)
	x, w := m.sideContent()
	y := l.PluginStart + l.PluginCount - 1
	move(m, x+w-4, y)
	line := strings.Split(screen(m), "\n")[y]
	require.That(t, ansi.Cut(line, x+w-4, x+w-2) == "✗ ", line)
	del, ok := m.pluginButtonAt(x+w-4, y)
	require.That(t, ok && del.ActionID == "del8", del)
	for _, col := range []int{x - 1, x + w - 3, x + w - 2, x + w - 1} {
		_, ok := m.pluginButtonAt(col, y)
		require.That(t, !ok, "padding or scrollbar clickable", col)
	}
	drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: x, Y: y}))
	expect(t, d, proto.MethodPluginsAct, &action)
	require.That(t, action.ActionID == "row8")
	noQueuedRequest(t, d)
}

func TestPluginDeleteInFullscreenSidebar(t *testing.T) {
	m, d := wideFixture(t)
	c := checklistCard()
	c.Blocks[0].Rows[2].Actions = []view.DisplayAction{deleteControl("delete-third")}
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}, PluginSidebar: []view.PluginCard{c}})
	m.update(tea.WindowSizeMsg{Width: 42, Height: 24})
	m.sideFocus = true
	_, l := sideLayout(m)
	require.That(t, m.lay.fullSide && l.PluginCount == 3)
	x, w := m.sideContent()
	y := l.PluginStart + 2
	move(m, x+w-2, y)
	mustContain(t, m, "✗")
	d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{}, nil })
	drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: x + w - 2, Y: y}))
	var q proto.PluginActParams
	expect(t, d, proto.MethodPluginsAct, &q)
	require.That(t, q.ActionID == "delete-third" && m.sideFocus)
}

func TestPluginBlockLocalNavigation(t *testing.T) {
	m, d := wideFixture(t)
	hideAllDashboardWidgets(m)
	rows := []view.DisplayRow{
		{Key: "first", Collapsed: true, Spans: []view.PluginSpan{{Text: "Expand first"}}, Blocks: []view.DisplayBlock{{Kind: "button", Action: &view.DisplayAction{ID: "fresh", Label: "Run child"}}}},
		{Key: "second", Collapsed: true, Spans: []view.PluginSpan{{Text: "Expand second"}}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "Wrong child"}}},
	}
	card := view.PluginCard{ID: "sample.card", Title: "Demo", Text: "legacy", Blocks: []view.DisplayBlock{
		{Kind: "tabs", Key: "views", Action: &view.DisplayAction{ID: "parent", Label: "Forbidden"}, Tabs: []view.DisplayTab{
			{Key: "a", Title: "Summary", Blocks: []view.DisplayBlock{{Kind: "field", Label: "Info", Text: "overview"}}},
			{Key: "b", Title: "Details", Blocks: []view.DisplayBlock{{Kind: "list", Rows: rows}}},
		}},
	}}
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}, PluginSidebar: []view.PluginCard{card}})
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{card}}
	hit := func(label string) render.PluginButton {
		t.Helper()
		lines := strings.Split(screen(m), "\n")
		for _, b := range m.lay.pluginButtons {
			if !m.inSide(b.X) && strings.Contains(ansi.Cut(lines[b.Y], b.X, b.X+b.Width), label) {
				return b
			}
		}
		t.Fatalf("missing %s, %v", label, m.lay.pluginButtons)
		return render.PluginButton{}
	}
	mustContain(t, m, "Info: overview")
	click := func(b render.PluginButton) { drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: b.X, Y: b.Y})) }
	click(hit("Details"))
	click(hit("Expand first"))
	mustContain(t, m, "Run child", "Info: overview") // Sidebar is a separate instance.
	next := card
	next.Blocks = []view.DisplayBlock{card.Blocks[0]}
	next.Blocks[0].Tabs = []view.DisplayTab{card.Blocks[0].Tabs[1], card.Blocks[0].Tabs[0]}
	next.Blocks[0].Tabs[0].Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{rows[1], rows[0]}}}
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{next}}
	mustNotContain(t, m, "Wrong child")
	child := hit("Run child")
	for _, b := range m.lay.pluginButtons {
		require.That(t, b.ActionID != "parent")
	}
	d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{}, nil })
	click(child)
	var q proto.PluginActParams
	expect(t, d, proto.MethodPluginsAct, &q)
	require.That(t, q.ActionID == "fresh" && q.Blocks, q)
	click(hit("Summary"))
	require.That(t, m.clickPluginButton(child) == nil, "hidden child fired")
	noQueuedRequest(t, d)
}

func TestPluginFoldActionClicks(t *testing.T) {
	m, d := wideFixture(t)
	hideAllDashboardWidgets(m)
	row := view.DisplayRow{
		Key: "build", Checked: new(true), Collapsed: true, Spans: []view.PluginSpan{{Text: "Build"}},
		Marker: []view.PluginSpan{{Text: "◆"}}, Timer: &view.DisplayTimer{StartedAt: 1000, FinishedAt: 13000},
		Action:  &view.DisplayAction{ID: "toggle", Label: "Reopen"},
		Actions: []view.DisplayAction{{ID: "inspect", Label: "Inspect"}},
		Blocks:  []view.DisplayBlock{{Kind: "button", Action: &view.DisplayAction{ID: "child", Label: "Details"}}},
	}
	c := view.PluginCard{ID: "demo.build", Title: "Jobs", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}}
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}})
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{c}}
	d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{}, nil })
	click := func(label string) tea.Cmd {
		t.Helper()
		x, y := viewCell(t, m, label)
		return m.click(tea.Mouse{Button: tea.MouseLeft, X: x, Y: y})
	}
	check := func(id string) {
		t.Helper()
		var q map[string]any
		viewRequest(t, d, proto.MethodPluginsAct, &q)
		require.That(t, len(q) == 3 && q["blocks"] == true && q["cardId"] == c.ID && q["actionId"] == id, q)
	}
	mustContain(t, m, "Build", "◆", "12s", "Inspect")
	mustNotContain(t, m, "Details")
	for _, label := range []string{"✓", "[Inspect]"} {
		x, y := viewCell(t, m, label)
		target, ok := m.pluginButtonAt(x, y)
		require.That(t, ok)
		// Publishing the same ID and label in the other role must not authorize an old click.
		*row.Action, row.Actions[0] = row.Actions[0], *row.Action
		require.That(t, m.clickPluginButton(target) == nil, "reassigned control fired", target)
		*row.Action, row.Actions[0] = row.Actions[0], *row.Action
	}
	pending := click("✓")
	drain(t, m, click("[Inspect]"))
	drain(t, m, click("› ◆"))
	mustContain(t, m, "[Details]")
	noQueuedRequest(t, d)
	drain(t, m, pending)
	check("toggle")
	drain(t, m, click("[Inspect]"))
	check("inspect")
	x, y := viewCell(t, m, "[Details]")
	child, ok := m.pluginButtonAt(x, y)
	require.That(t, ok && child.ActionID == "child")
	drain(t, m, click("[Details]"))
	check("child")
	drain(t, m, click("⌄ ◆"))
	mustNotContain(t, m, "[Details]")
	require.That(t, m.clickPluginButton(child) == nil, "hidden child fired")
	noQueuedRequest(t, d)
}

func TestPluginFoldCheckedReadOnly(t *testing.T) {
	m, d := modelFixture(t)
	row := view.DisplayRow{
		Checked: new(false), Collapsed: true, Spans: []view.PluginSpan{{Text: "Read only"}},
		Blocks: []view.DisplayBlock{{Kind: "text", Text: "Nested body"}},
	}
	m.openPluginView(m.cur, &view.PluginView{Container: "modal", Title: "Jobs",
		Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}}, false)
	mustContain(t, m, "☐", "Read only")
	mustNotContain(t, m, "Nested body")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "☐", "Nested body")
	press(t, m, key(tea.KeyEnter))
	mustNotContain(t, m, "Nested body")
	noQueuedRequest(t, d)
}

func TestPluginBlockPublishedActions(t *testing.T) {
	m, d := wideFixture(t)
	hideAllDashboardWidgets(m)
	items := []view.DisplayRow{{
		Key: "one", Checked: new(false), Spans: []view.PluginSpan{{Text: "Alpha"}},
		Action:  &view.DisplayAction{ID: "id1", Label: "Mark complete"},
		Actions: []view.DisplayAction{{ID: "more", Label: "Inspect"}},
		Blocks:  []view.DisplayBlock{{Kind: "line", Text: "Details", Action: &view.DisplayAction{ID: "details", Label: "Read details"}}},
	}}
	c := view.PluginCard{ID: "sample.card", Title: "Generic", Text: "fallback", Blocks: []view.DisplayBlock{
		{Kind: "list", Rows: items},
		{Kind: "meter", Label: "Remaining", Tone: "warning", Percent: new(0.0), ResetAt: 1, Action: &view.DisplayAction{ID: "meter", Label: "Show usage"}},
		{Kind: "table", Table: [][]string{{"Name", "Count"}, {"safe", "19"}}},
		{Kind: "section", Label: "Group", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "hidden"}}},
	}}
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginBlocks, proto.FeaturePluginActions}})
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{c}}
	mustContain(t, m, "Remaining", "0%", "0m", "Inspect", "safe", "19")
	mustNotContain(t, m, "fallback", "hidden")
	d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{}, nil })
	for _, id := range []string{"meter", "more", "details", "id1"} {
		var target render.PluginButton
		for _, b := range m.lay.pluginButtons {
			if b.ActionID == id {
				target = b
				break
			}
		}
		require.That(t, target.Width > 0, id)
		if id == "id1" {
			items[0].Action.ID = "replacement"
			require.That(t, m.clickPluginButton(target) == nil, "replaced action fired")
			items[0].Action.ID = id
		}
		drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: target.X, Y: target.Y}))
		var q proto.PluginActParams
		expect(t, d, proto.MethodPluginsAct, &q)
		require.That(t, q.ActionID == id && q.Blocks && q.CardID == c.ID, q)
	}
	noQueuedRequest(t, d)
}

// hideAllDashboardWidgets leaves only plugin cards on the dashboard.
func hideAllDashboardWidgets(m *Model) {
	m.opts.Dashboard = config.DashboardLayout(nil).Normalized()
	for i := range m.opts.Dashboard {
		m.opts.Dashboard[i].Hidden = true
	}
}
