package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func openSetting(t *testing.T, m *Model) *popup {
	t.Helper()
	typeText(t, m, "/setting")
	press(t, m, key(tea.KeyEnter))
	p := m.findPopup("setting")
	require.That(t, p != nil, "no settings popup")
	return p
}

func TestSettingShortcutPreservesDraft(t *testing.T) {
	m, d := wideFixture(t)
	typeText(t, m, "draft")
	press(t, m, key('s', tea.ModCtrl))
	p := m.findPopup("setting")
	require.That(t, p != nil && p.settings.group == "appearance")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.top() == nil && m.cur.editor.Value() == "draft")
	noQueuedRequest(t, d)
}

// The cursor and the applied check are separate, like in the model picker.
func TestSettingRowsFollowModelPickerStyle(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	press(t, m, key(tea.KeyEnter))
	applied := p.selected
	press(t, m, key(tea.KeyDown))
	rows, g := m.renderPopup(p, 100, 24)
	cell := func(i int) string {
		return ansi.Cut(ansi.Strip(rows[g.optionY+i-g.first]), g.optionLeft, g.optionRight)
	}
	cursor, check := cell(p.selected), cell(applied)
	require.That(t, strings.HasPrefix(cursor, "▎ ") && !strings.Contains(cursor, "▸") && !strings.Contains(cursor, "✓"), cursor)
	require.That(t, strings.HasPrefix(check, "  ") && strings.HasSuffix(check, " ✓"), check)
	require.That(t, strings.Contains(rows[g.optionY+p.selected-g.first], "\x1b[48;"), "cursor row has no background", rows[g.optionY+p.selected-g.first])
}

func TestSettingDirectGroupsAndConnection(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodUsageSettings, fixedReply(proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil))
	d.on(proto.MethodPluginsList, fixedReply(proto.PluginList{}, nil))
	m.daemonURL = "ws://user:do-not-print@example.test/ws?token=test"
	m.info.Hostname = "\x1b[31mbuild-box"
	for _, tc := range []struct{ arg, group string }{
		{"appearance", "appearance"}, {"quota", "quota"},
		{"plugins", "plugins"}, {"connection", "connection"}, {"unknown", "appearance"},
	} {
		typeText(t, m, "/setting "+tc.arg)
		press(t, m, key(tea.KeyEnter))
		p := m.findPopup("setting")
		require.That(t, p != nil && p.settings.group == tc.group && m.top() == p, tc)
		switch tc.group {
		case "quota":
			expectUsageRequest(t, d, "usage.settings", `{}`)
		case "plugins":
			expect(t, d, proto.MethodPluginsList, nil)
		}
		if tc.group == "connection" {
			rows, _ := m.renderPopup(p, 100, 20)
			text := ansi.Strip(strings.Join(rows, "\n"))
			require.That(t, strings.Contains(text, "已连接") && strings.Contains(text, "build-box") && !strings.Contains(text, "do-not-print"), text)
			press(t, m, key(tea.KeyEnter))
			require.That(t, m.top().tag == "daemon" && m.findPopup("setting") == nil)
		}
		press(t, m, key(tea.KeyEscape))
		require.That(t, m.top() == nil, tc)
	}
	noQueuedRequest(t, d)
}

func TestSettingGroupSwitchPreview(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodUsageSettings, fixedReply(proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil))
	p := openSetting(t, m)
	original := m.opts.ThemeName
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	require.That(t, m.opts.ThemeName != original)
	press(t, m, key(tea.KeyTab))
	require.That(t, p.settings.group == "quota" && m.opts.ThemeName == original && m.themePreview == nil)
	expectUsageRequest(t, d, "usage.settings", `{}`)
	d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{}}, nil))
	press(t, m, key(tea.KeyTab, tea.ModShift), key(tea.KeyTab, tea.ModShift))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, p.settings.group == "connection")
	press(t, m, key(tea.KeyTab), key(tea.KeyTab))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	require.That(t, p.settings.group == "appearance")
}

func TestSettingPanelAdaptsAndHitsOnlyLabels(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
		m.setLanguage(lang)
		m.refreshSettings(p, "links")
		for _, size := range [][2]int{{120, 32}, {92, 20}, {80, 16}, {70, 24}, {60, 12}, {50, 11}, {32, 9}, {10, 3}} {
			w, h := size[0], size[1]
			p.selectValue("theme") // scroll to the top on short screens
			m.renderPopup(p, w, h)
			p.selectValue("links")
			box, g := m.renderPopup(p, w, h)
			require.Thatf(t, g.h == len(box) && g.w <= w && g.h <= h && p.selected >= g.first && p.selected < g.first+g.rows, "%dx%d: selected row outside visible panel: %+v", w, h, g)
			for _, row := range box {
				require.Thatf(t, ansi.StringWidth(row) == g.w, "%dx%d: wrong cell width: %q", w, h, row)
			}
			if w < 54 {
				require.That(t, g.optionRight == 0 || g.optionRight == g.w-3, "expected inline values", g)
				continue
			}
			require.That(t, g.optionRight > 0, "expected a split panel")
			for i, o := range p.options[g.first : g.first+g.rows] {
				left := ansi.Cut(ansi.Strip(box[g.optionY+i]), g.optionLeft, g.optionRight)
				require.Thatf(t, strings.TrimSpace(strings.TrimPrefix(left, "▎")) == o.label, "%dx%d: expected only %q in navigation, got %q", w, h, o.label, left)
			}
			o := p.options[p.selected]
			var detail strings.Builder
			for _, row := range box[g.optionY : g.h-3] {
				detail.WriteString(ansi.Cut(ansi.Strip(row), g.optionRight+3, g.w-3))
			}
			plain := func(v string) string { return strings.Join(strings.Fields(v), "") }
			content := plain(detail.String())
			require.That(t, strings.Contains(content, plain(o.detail)), "missing current value", content)
			require.That(t, strings.Contains(content, plain(o.hint)) && !strings.Contains(content, plain(p.options[0].hint)), content)
		}
	}

	p.selectValue("language")
	box, g := m.renderPopup(p, 80, 16)
	require.That(t, strings.Contains(ansi.Strip(box[g.optionY]), "English"), "language value missing")
	drain(t, m, m.popupClick(p, g, g.optionRight+2, g.optionY+1))
	require.That(t, m.opts.Theme.Language == i18n.English && p.selected == 1, "click in read-only detail pane changed a preference")
	drain(t, m, m.popupClick(p, g, g.optionLeft+1, g.optionY+1))
	box, _ = m.renderPopup(p, 80, 16)
	require.That(t, m.opts.Theme.Language == i18n.Chinese && strings.Contains(ansi.Strip(box[g.optionY]), "中文"), "clicking the label did not update the details")
}

func TestSettingDetailsFollowPreferences(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodUsageSettings, fixedReply(proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil))
	p := openSetting(t, m)
	details := func(value string) string {
		p.selectValue(value)
		box, g := m.renderPopup(p, 70, 16)
		var lines []string
		for _, row := range box[g.optionY : g.h-3] { // the pane may run below the list
			lines = append(lines, ansi.Cut(ansi.Strip(row), g.optionRight, g.w))
		}
		return strings.Join(lines, "\n")
	}
	require.That(t, strings.Contains(details("theme"), "✓ 就绪"), "missing theme sample")
	press(t, m, key(tea.KeyTab))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	noQueuedRequest(t, d)
}

// Only Tab and Shift+Tab change groups. Left can still return from a detail.
func TestSettingTabNavigation(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodUsageSettings, fixedReply(proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil))
	d.on(proto.MethodPluginsList, fixedReply(proto.PluginList{}, nil))
	p := openSetting(t, m)
	d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{}}, nil))
	d.on(proto.MethodDelegatesList, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{}}, nil))
	groups := m.settingGroups()
	require.That(t, p.settings.group == "appearance" && len(p.options) == 4)

	style, links := m.opts.Theme.MessageStyle, m.opts.LinkClick
	for i := range p.options {
		p.selected = i
		for _, arrow := range []rune{tea.KeyRight, tea.KeyLeft} {
			press(t, m, key(arrow))
			require.That(t, m.top() == p && p.settings.group == "appearance" && p.selected == i, arrow, p.settings.group, p.selected)
		}
	}
	require.That(t, m.opts.Theme.MessageStyle == style && m.opts.LinkClick == links && m.opts.Theme.Language == i18n.Chinese)
	noQueuedRequest(t, d)

	for i := range groups {
		press(t, m, key(tea.KeyTab))
		require.That(t, p.settings.group == groups[(i+1)%len(groups)].id, i, p.settings.group)
	}
	expectUsageRequest(t, d, "usage.settings", `{}`)
	expect(t, d, proto.MethodPluginsList, nil)
	expectUsageRequest(t, d, proto.MethodDelegatesList, `{}`)
	expectUsageRequest(t, d, "backend.tools", `{}`)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	require.That(t, p.settings.group == groups[len(groups)-1].id && m.top() == p, "Shift+Tab did not wrap")
	press(t, m, key(tea.KeyTab))
	require.That(t, p.settings.group == "appearance", "Tab did not wrap")

	original := m.opts.ThemeName
	p.selectValue("theme")
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	require.That(t, m.themePreview != nil && m.opts.ThemeName != original, "Enter did not open themes")
	help := func() string {
		rows, g := m.renderPopup(p, 100, 24)
		return ansi.Strip(rows[g.h-2])
	}
	require.That(t, strings.Contains(help(), "tab 分组") && !strings.ContainsAny(help(), "←→"), help())
	press(t, m, key(tea.KeyLeft))
	require.That(t, strings.Contains(help(), "tab 分组") && !strings.ContainsAny(help(), "←→"), help())
	if o, _ := p.chosen(); p.stash != nil || p.settings.group != "appearance" || o.value != "theme" || m.opts.ThemeName != original || m.themePreview != nil {
		t.Fatalf("left did not restore the theme menu: %+v %s", o, m.opts.ThemeName)
	}
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown), key(tea.KeyRight))
	require.That(t, p.settings.group == "appearance" && m.themePreview != nil && m.opts.ThemeName != original)
	press(t, m, key(tea.KeyTab))
	require.That(t, p.settings.group == "quota" && m.opts.ThemeName == original && m.themePreview == nil, "Tab kept the theme preview")

	expectUsageRequest(t, d, "usage.settings", `{}`)
	require.That(t, p.settings.group == "quota")
	press(t, m, key(tea.KeyLeft))
	require.That(t, p.settings.group == "quota")
	noQueuedRequest(t, d)
}

func TestSettingActiveTabReturnsFromThemePreview(t *testing.T) {
	m, d := wideFixture(t)
	p := openSetting(t, m)
	original := m.opts.ThemeName
	for _, width := range []int{100, 42} {
		press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
		require.That(t, m.opts.ThemeName != original)
		_, g := m.renderPopup(p, width, 18)
		for _, tab := range g.settingTabs {
			if tab.id == p.settings.group {
				drain(t, m, m.popupClick(p, g, 3+tab.x, 1))
			}
		}
		o, _ := p.chosen()
		require.That(t, m.top() == p && o.value == "theme" && m.opts.ThemeName == original && m.themePreview == nil, width)
	}
	noQueuedRequest(t, d)
}

func TestSettingShortScreenKeepsTabs(t *testing.T) {
	m, d := wideFixture(t)
	typeText(t, m, "unsent")
	press(t, m, key('s', tea.ModCtrl), key(tea.KeyEnter), key(tea.KeyDown))
	for _, h := range []int{13, 10, 9} {
		checkGeometry(t, m, 42, h)
		g := m.lay.popup
		require.That(t, len(g.settingTabs) > 0 && g.h >= 9 && g.h <= h, h, g)
	}
	g := m.lay.popup
	clickAt(t, m, m.lay.mainX+g.x+3+g.settingTabs[0].x, g.y+1)
	require.That(t, m.themePreview == nil && m.top().settings.group == "appearance")
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.top() == nil && m.cur.editor.Value() == "unsent")
	noQueuedRequest(t, d)
}

func setSettingKeys(t *testing.T, m *Model, keys string) {
	t.Helper()
	path := filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"keybindings":`+keys+`}`), 0600))
	_, bindings, err := config.ReadPreferences().Load()
	require.NoError(t, err)
	m.opts.Keys = bindings
}

func TestSettingHelpUsesRemappedKeys(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	setSettingKeys(t, m, `{
		"tui.select.confirm":"ctrl+n","tui.select.cancel":"f12",
		"tui.select.up":"ctrl+left","tui.select.down":"shift+right"
	}`)
	for _, tc := range []struct {
		lang             i18n.Language
		confirm, dismiss string
		move             string
	}{
		{i18n.Chinese, "^N 打开", "F12 关闭", "^←/shift+→ 选择"},
		{i18n.English, "^N open", "F12 close", "^←/shift+→ select"},
	} {
		m.setLanguage(tc.lang)
		help := m.settingsHelp(p, 80)
		require.That(t, strings.HasPrefix(help, tc.move) && strings.Contains(help, tc.confirm) && strings.Contains(help, tc.dismiss), help)
		help = m.settingsHelp(p, 20)
		require.That(t, strings.Contains(help, "tab") && strings.Contains(help, tc.confirm) && ansi.StringWidth(help) <= 20, help)
	}
	press(t, m, key('n', tea.ModCtrl))
	require.That(t, m.themePreview != nil, "remapped confirmation did not open theme selection")
	press(t, m, key(tea.KeyF12))
	require.That(t, m.themePreview == nil, "remapped cancel did not close theme selection")
}

// The top tabs keep the active group visible without shifting the editor.
func TestSettingSectionsStayInPlace(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	d.on(proto.MethodPluginsList, fixedReply(proto.PluginList{Plugins: []proto.PluginInfo{{ID: "demo", Available: true}}}, nil))
	d.on(proto.MethodUsageSettings, fixedReply(proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil))
	d.on(proto.MethodDelegatesList, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{}}, nil))
	d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{{InstanceID: "work"}}}, nil))
	p := openSetting(t, m)
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
		m.setLanguage(lang)
		for _, size := range [][2]int{{100, 24}, {70, 16}, {60, 12}, {59, 24}, {90, 11}, {50, 11}, {44, 9}, {32, 12}} {
			_, root := m.renderPopup(p, size[0], size[1])
			for _, group := range m.settingGroups() {
				// Every next group must be clickable, even when its label
				// overflows. Only wraparound may require the keyboard.
				_, cur := m.renderPopup(p, size[0], size[1])
				i := slices.IndexFunc(cur.settingTabs, func(h filterTab) bool { return h.id == group.id })
				require.That(t, i >= 0 || group.id == "appearance", size, group.id, cur.settingTabs)
				if i >= 0 {
					drain(t, m, m.popupClick(p, cur, cur.x+3+cur.settingTabs[i].x, cur.y+1))
				} else {
					press(t, m, key(tea.KeyTab))
				}
				require.That(t, p.settings.group == group.id && m.top() == p, size, group.id)
				hit := group.id
				check := func() popupGeom {
					t.Helper()
					rows, g := m.renderPopup(p, size[0], size[1])
					require.That(t, g.w == root.w && g.h == root.h && g.optionY == root.optionY, size, hit, root, g)
					require.That(t, g.optionY == 3 && strings.Contains(ansi.Strip(rows[2]), strings.Repeat("─", g.w-6)), "expected a divider directly below the tabs", size, hit, rows[2])
					if size[0] >= 60 && size[1] >= 12 {
						require.That(t, g.optionRight == root.optionRight && g.optionRight < g.w/2, size, hit, g.optionRight, root.optionRight)
						require.That(t, ansi.Cut(ansi.Strip(rows[g.optionY]), g.optionRight, g.optionRight+3) == " │ ", size, hit, rows[g.optionY])
					} else {
						require.That(t, g.optionRight == g.w-3 && g.previewEntry == nil, size, hit, g.optionRight)
					}
					help := ansi.Strip(rows[g.h-2])
					require.That(t, strings.Contains(help, "tab"), size, hit, help)
					require.That(t, strings.Count(ansi.Strip(strings.Join(rows, "\n")), "╭") == 1, "nested settings frame", size, hit)
					require.That(t, p.selected >= g.first && p.selected < g.first+g.rows, size, hit, p.selected, g)
					for _, row := range rows {
						require.That(t, ansi.StringWidth(row) == root.w, size, hit, row)
					}
					active := false
					for _, h := range g.settingTabs {
						require.That(t, h.x >= 0 && 3+h.x+h.width <= g.w-3, size, hit, h)
						active = active || h.id == p.settings.group
					}
					require.That(t, active, "active tab hidden", size, hit, g.settingTabs)
					return g
				}
				g := check()
				if size[0] >= 60 {
					require.That(t, g.optionLeft == 3, hit, root, g)
					drain(t, m, m.popupClick(p, g, 1, g.optionY+1))
					require.That(t, p.selected == 0 && m.top() == p)
				}
				if hit == "appearance" {
					press(t, m, key(tea.KeyEnter))
					g = check()
					drain(t, m, m.popupClick(p, g, g.optionLeft+1, g.optionY+1))
					require.That(t, p.selected == g.first+1 && m.opts.ThemeName == p.options[p.selected].value, "theme click did not preview")
				}
				p.moveTo(m, len(p.options)-1)
				check()
				if hit == "appearance" {
					press(t, m, key(tea.KeyEscape))
					back := check()
					require.That(t, back.first == 0 && p.options[p.selected].value == "theme", size, hit, root, back)
				}
			}
		}
	}
}

func TestSettingPanelActionFollowsFocus(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	for _, tc := range []struct{ value, action, hint string }{
		{"theme", "打开", "浏览配色方案"}, {"language", "切换", "切换界面显示语言"},
		{"links", "切换", "选择单击时打开还是复制"},
	} {
		p.selectValue(tc.value)
		rows, g := m.renderPopup(p, 92, 20)
		text := ansi.Strip(strings.Join(rows, "\n"))
		require.Thatf(t, len(rows) <= 20 && g.rows == len(p.options) && strings.Contains(text, tc.hint) && strings.Contains(ansi.Strip(rows[g.h-2]), tc.action), "detail or action missing for %s:\n%s", tc.value, text)
	}
}

func TestSettingMenuAndBack(t *testing.T) {
	m, d := wideFixture(t)
	p := openSetting(t, m)
	mustContain(t, m, "外观", "主题", "语言", "额度")
	p.selectValue("links")
	mustContain(t, m, "选择单击时打开还是复制")

	// The link click row flips and saves in place, keeping the same row.
	press(t, m, key(tea.KeyEnter))
	mode, err := config.ReadPreferences().LinkClick()
	require.That(t, m.opts.LinkClick == config.LinkClickCopy && mode == config.LinkClickCopy && err == nil, "link click not saved", mode, err)
	require.That(t, m.findPopup("setting") == p && len(m.modals) == 1, "settings did not stay open once")
	o, _ := p.chosen()
	require.Thatf(t, o.value == "links" && o.detail == m.linkClickName(config.LinkClickCopy), "row %+v", o)

	d.on(proto.MethodUsageSettings, fixedReply(proto.UsageSettings{Available: true}, nil))
	press(t, m, key(tea.KeyTab))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	require.That(t, m.top() == p && p.settings.group == "quota" && len(m.modals) == 1)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, m.top() == p && p.settings.group == "appearance")

	// Theme: moving previews the palette on the whole client; Esc restores it and returns.
	original, accent := m.opts.ThemeName, m.opts.Theme.Accent
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	require.That(t, m.top().tag == "setting" && m.top().title == "设置 / 主题" && m.opts.ThemeName != original && m.opts.Theme.Accent != accent, "theme preview not applied to the client")
	require.That(t, config.ReadPreferences().ThemeName() != m.opts.ThemeName, "preview saved the theme")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.opts.ThemeName == original && m.findPopup("setting") != nil && len(m.modals) == 1, "theme esc did not restore and return")
	// Leaving the page any other way restores the theme too.
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	m.modals = nil
	m.update(nil)
	require.That(t, m.opts.ThemeName == original && m.themePreview == nil, "a dropped theme page left its preview")
	typeText(t, m, "/setting")
	press(t, m, key(tea.KeyEnter))
	press(t, m, key(tea.KeyEscape))
	require.That(t, len(m.modals) == 0, "settings not closed")
	noQueuedRequest(t, d)
}

// The message style row cycles style1 → style2 → style3, saves, and survives
// a theme switch.
func TestSettingMessageStyleCyclesAndSaves(t *testing.T) {
	m, d := wideFixture(t)
	m.opts.Theme.MessageStyle = config.MessageStyle1
	p := openSetting(t, m)
	p.selectValue("messages")
	for _, want := range []string{config.MessageStyle2, config.MessageStyle3, config.MessageStyle1, config.MessageStyle2} {
		for _, tab := range m.tabs {
			tab.dirty = false
		}
		press(t, m, key(tea.KeyEnter))
		got, err := config.ReadPreferences().MessageStyle()
		require.That(t, m.opts.Theme.MessageStyle == want && got == want && err == nil, want, m.opts.Theme.MessageStyle, got, err)
		for _, tab := range m.tabs {
			require.That(t, tab.dirty, "tab not invalidated")
		}
		o, _ := p.chosen()
		require.Thatf(t, o.value == "messages" && o.detail == "style "+want[len("style"):] && m.findPopup("setting") == p && len(m.modals) == 1, "row %+v", o)
	}
	th, _ := config.LoadTheme("gradient-classic")
	m.setTheme(th, "gradient-classic")
	require.That(t, m.opts.Theme.MessageStyle == config.MessageStyle2, "theme switch dropped the message style")
	noQueuedRequest(t, d)
}

func TestSettingsOnlyPreferenceCommand(t *testing.T) {
	m, _ := modelFixture(t)
	for _, name := range []string{"theme", "sidebar", "terminal", "setting"} {
		want := name == "setting"
		_, ok := findBuiltin(name)
		require.Thatf(t, ok == want, "builtin %s: %v", name, ok)
		found := false
		for _, item := range m.slashItems(m.cur, name) {
			if item.label == "/"+name {
				found = true
			}
		}
		require.Thatf(t, found == want, "completion %s: %v", name, found)
	}
}
