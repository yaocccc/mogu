package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// The main frame's own copy follows the UI language; data (branch, model,
// owner, plan status) stays as received.

func TestFrameCopyFollowsLanguage(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Busy = false
		meta.Model = view.ModelInfo{ID: "gpt-6-astra", ContextWindow: 1000000}
		meta.Thinking = "high"
		meta.Git = &view.GitStatus{Branch: "main"}
	})
	footer := func() string { return ansi.Strip(m.inputFooter(tb, 86, 0)) }
	if f := footer(); !strings.HasPrefix(f, "↵ 发送  ^j 换行") || !strings.HasSuffix(f, " main · gpt-6-astra(high)") {
		t.Fatalf("zh footer %q", f)
	}
	m.setLanguage(i18n.English)
	if f := footer(); !strings.HasPrefix(f, "↵ send  ^j newline") || !strings.HasSuffix(f, " main · gpt-6-astra(high)") {
		t.Fatalf("en footer %q", f)
	}
	screen(m)
	if tb.editor.Area.Placeholder != "Message pi…  /command  @file" {
		t.Fatalf("placeholder %q", tb.editor.Area.Placeholder)
	}

	// Ownership and failure states keep the owner and the error verbatim.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.ReadOnly, meta.Owner = true, "PID 42" })
	if s := ansi.Strip(m.workingLine(tb)); s != "Read-only · held by another instance · PID 42" {
		t.Fatalf("en read-only %q", s)
	}
	m.setLanguage(i18n.Chinese)
	if s := ansi.Strip(m.workingLine(tb)); s != "只读 · 由另一个实例写入 · PID 42" {
		t.Fatalf("zh read-only %q", s)
	}
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.ReadOnly, meta.Phase, meta.Error = false, proto.PhaseFailed, "pi exited 7"
	})
	if s := ansi.Strip(m.workingLine(tb)); s != "Pi 已退出：pi exited 7 · 发送消息以重试" {
		t.Fatalf("zh failed %q", s)
	}
	m.setLanguage(i18n.English)
	if s := ansi.Strip(m.workingLine(tb)); s != "Pi exited: pi exited 7 · send a message to retry" {
		t.Fatalf("en failed %q", s)
	}
	// Disconnected: the reconnect line.
	m.conn = nil
	if s := ansi.Strip(m.workingLine(tb)); !strings.HasPrefix(s, "⚠ Disconnected from the daemon · reconnecting in ") || containsHan(s) {
		t.Fatalf("en disconnected %q", s)
	}
}

func TestDashboardSettingsFollowLanguage(t *testing.T) {
	m, _ := modelFixture(t)
	p := enterDashboardPage(t, m)
	if p.title != "设置 / Dashboard" || p.options[0].label != "[显示] 活动" || p.options[len(p.options)-2].label != "恢复默认布局" || p.options[len(p.options)-1].label != "应用并保存" {
		t.Fatalf("zh settings %q %+v", p.title, p.options)
	}
	m.setLanguage(i18n.English)
	m.refreshDashboardSettings(p, "")
	if p.title != "Settings / Dashboard" || p.options[0].label != "[on]  Activity" || p.options[len(p.options)-3].label != "Welcome message…" ||
		p.options[len(p.options)-2].label != "Restore default layout" || p.options[len(p.options)-1].label != "Apply and save" || !strings.HasPrefix(p.help, "Space toggle · [ ] move · ") {
		t.Fatalf("en settings %q %+v %q", p.title, p.options, p.help)
	}
	for _, o := range p.options {
		require.Thatf(t, !containsHan(o.label+o.detail), "Chinese left in %+v", o)
	}
	shortcuts := m.dashboardModel(m.cur).Shortcuts
	require.Thatf(t, len(shortcuts) == 4 && shortcuts[0].Label == "Select model" && shortcuts[3].Label == "All shortcuts", "en shortcuts %+v", shortcuts)
	m.setLanguage(i18n.Chinese)
	if s := m.dashboardModel(m.cur).Shortcuts; s[0].Label != "选择模型" || s[3].Label != "全部快捷键" {
		t.Fatalf("zh shortcuts %+v", s)
	}
}

// The inspector buttons are measured in the current language: English
// " Close ×" is a cell wider than " 关闭 ×", and its last cell must close.
func TestToolInspectorButtonsFollowLanguage(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, _ := inspectorFixture(t, 160, 40, right, writeTool())
		m.setLanguage(i18n.English)
		rect := inspectTarget(t, m, false)
		require.Thatf(t, rect.w == ansi.StringWidth(" View ↗ "), "button width %d", rect.w)
		move(m, rect.x, rect.y)
		rows := rowsOf(m)
		if got := ansi.Cut(rows[rect.y], rect.x, rect.x+rect.w); got != " View ↗ " {
			t.Fatalf("button %q", got)
		}
		clickCell(m, rect.x+rect.w-1, rect.y)
		require.That(t, m.inspectorOpen(), "not opened")
		screen(m)
		closeRect, ok := m.inspectorCloseRect()
		if !ok || closeRect.w != 8 || !strings.Contains(rowsOf(m)[closeRect.y], " Close ×") || !strings.Contains(screen(m), "· wheel · Esc") {
			t.Fatalf("close button %+v\n%s", closeRect, screen(m))
		}
		require.That(t, m.pointerShapeAt(closeRect.x+closeRect.w-1, closeRect.y) == pointerHand, "last cell of Close × is not a pointer target")
		clickCell(m, closeRect.x+closeRect.w-1, closeRect.y)
		require.That(t, !m.inspectorOpen(), "last cell of Close × did not close")

		// Back in Chinese the narrower labels are measured again.
		m.setLanguage(i18n.Chinese)
		rect = inspectTarget(t, m, false)
		move(m, rect.x, rect.y)
		if got := ansi.Cut(rowsOf(m)[rect.y], rect.x, rect.x+rect.w); got != " 查看 ↗ " {
			t.Fatalf("zh button %q", got)
		}
		clickCell(m, rect.x, rect.y)
		screen(m)
		closeRect, _ = m.inspectorCloseRect()
		require.Thatf(t, closeRect.w == 7 && strings.Contains(screen(m), "· 滚轮 · Esc"), "zh close %+v", closeRect)
	})
}

// A Worker task page explains the missing transcript in the UI language.
func TestWorkerTaskReasonFollowsLanguage(t *testing.T) {
	m, _ := inspectorFixture(t, 160, 40, false, workerTool())
	m.setLanguage(i18n.English)
	rect := inspectTarget(t, m, true)
	move(m, rect.x, rect.y)
	clickCell(m, rect.x, rect.y)
	if !m.inspectorOpen() || !strings.Contains(screen(m), "This task saved no session recording") || !strings.Contains(screen(m), "Brief details · Port cards") {
		t.Fatalf("en task page\n%s", screen(m))
	}
	m.setLanguage(i18n.Chinese)
	if !strings.Contains(screen(m), "该任务未保存会话记录") || !strings.Contains(screen(m), "简要详情 · Port cards") {
		t.Fatalf("zh task page\n%s", screen(m))
	}
}

// The RECENTS tooltip's delete button is measured in the current language.
func TestRecentDeleteLabelFollowsLanguage(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	m.setLanguage(i18n.English)
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: 1}}
	_, layout := sideLayout(m)
	m.update(tea.MouseMotionMsg{X: m.sideX() + 3, Y: layout.HistoryStart})
	box, ok := m.sidebarTooltipBox()
	require.That(t, ok, "no tooltip")
	dx, dy, dw := box.deleteRect()
	require.Thatf(t, dw == ansi.StringWidth(" Delete "), "delete width %d", dw)
	m.update(tea.MouseMotionMsg{X: dx + dw - 1, Y: dy})
	mustContain(t, m, " Delete ")
	mustNotContain(t, m, "删除")
	drain(t, m, m.update(tea.MouseClickMsg{X: dx + dw - 1, Y: dy, Button: tea.MouseLeft}))
	if p := m.top(); p == nil || !strings.Contains(p.message, "Old talk") {
		t.Fatal("the last cell of Delete did not ask for confirmation")
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}
