package tooldetail

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// Inspector copy follows the theme language; command text, paths and output
// stay exactly as the tool reported them.
func TestInspectorCopyFollowsThemeLanguage(t *testing.T) {
	items := []view.Item{
		{ToolName: "bash", Running: true, Arguments: json.RawMessage(`{"command":"echo hi","timeout":5}`)},
		{ToolName: "read", HasResult: true, Arguments: json.RawMessage(`{"path":"a.go"}`), Text: "package a"},
		{ToolName: "write", Running: true, Arguments: json.RawMessage(`{"path":"b.go","content":"x"}`)},
		{ToolName: "edit", HasResult: true, Arguments: json.RawMessage(`{"path":"c.go"}`), Details: json.RawMessage(`{"diff":"-a\n+b"}`)},
		{ToolName: "custom_tool", HasResult: true, Arguments: json.RawMessage(`{"k":1}`), Text: `{"ok":true}`},
	}
	var en, zh []string
	for _, item := range items {
		en = append(en, Render(item, config.Theme{Language: i18n.English}, 80, testHooks(t))...)
		zh = append(zh, Render(item, config.Theme{Language: i18n.Chinese}, 80, testHooks(t))...)
	}
	enText, zhText := strings.Join(en, "\n"), strings.Join(zh, "\n")
	for _, want := range []string{"⋯ Running…", "$ Command", "Parameters", "File · a.go · from line 1", "◌ writing b.go", "Content · 1 lines", "✓ Changes recorded", "Object · 1 fields", "Result"} {
		require.Thatf(t, strings.Contains(enText, want), "English inspector lacks %q:\n%s", want, enText)
	}
	for _, want := range []string{"⋯ 运行中…", "$ 命令", "参数", "文件 · a.go · 从第 1 行", "◌ 写入中 b.go", "内容 · 1 行", "✓ 已记录修改", "对象 · 1 个字段", "结果", "echo hi", "package a", "ok: true"} {
		require.Thatf(t, strings.Contains(zhText, want), "Chinese inspector lacks %q:\n%s", want, zhText)
	}
	for _, leftover := range []string{"Running", "Command", "Parameters", "from line", "writing", "Changes recorded", "fields", "Result"} {
		require.Thatf(t, !strings.Contains(zhText, leftover), "Chinese inspector keeps English %q:\n%s", leftover, zhText)
	}
}
