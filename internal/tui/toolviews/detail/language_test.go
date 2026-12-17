package detail

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// Every fixed label passed through L/Label, and every label table entry, has
// a Chinese translation; a missing entry would silently stay English.
func TestEveryLabelHasChineseCopy(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	call := regexp.MustCompile(`(?:v\.L|Label\(theme,)\(?\s*"((?:[^"\\]|\\.)*)"\)`)
	pair := regexp.MustCompile(`\{"[^"]+", "([^"]+)"[,}]`)
	tables := regexp.MustCompile(`(?s)(?:\[\]\[2\]string|\[\]struct\{[^}]*\})\{(.*?)\} \{`)
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "language.go" {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		var used []string
		for _, m := range call.FindAllStringSubmatch(string(src), -1) {
			used = append(used, m[1])
		}
		for _, table := range tables.FindAllStringSubmatch(string(src), -1) {
			for _, m := range pair.FindAllStringSubmatch(table[1], -1) {
				used = append(used, m[1])
			}
		}
		for _, label := range used {
			checked++
			if _, ok := labels[label]; !ok {
				t.Errorf("%s: label %q has no Chinese copy", f, label)
			}
		}
	}
	require.Thatf(t, checked >= 80, "scanned only %d labels; the pattern no longer matches the sources", checked)
}

func detailText(lang i18n.Language, name string, item view.Item, args, details map[string]any) string {
	var rows []string
	host := extensionapi.DetailHost{Theme: config.Theme{Language: lang}, Width: 80, Rows: &rows}
	host.Line = func(s, _ string) { rows = append(rows, s) }
	host.Heading = func(s string) { rows = append(rows, s) }
	host.Output = func(s string) { rows = append(rows, s) }
	host.Value = func(v any, _ string) {}
	host.Field = func(m map[string]any, key, label string) {
		if _, ok := m[key]; ok {
			rows = append(rows, label)
			delete(m, key)
		}
	}
	host.Scalar = func(v any) string { return "" }
	New(host).Render(name, item, args, details)
	return strings.Join(rows, "\n")
}

func TestDetailsFollowThemeLanguage(t *testing.T) {
	item := view.Item{ToolName: "ask_question", Running: true}
	args := map[string]any{"questions": []any{map[string]any{"question": "Pick", "multiSelect": true}}}
	en := detailText(i18n.English, "ask_question", item, args, map[string]any{})
	zh := detailText(i18n.Chinese, "ask_question", item, args, map[string]any{})
	require.Thatf(t, strings.Contains(en, "Waiting for answer") && strings.Contains(en, "Multiple choices") && strings.Contains(en, "Pick"), "English detail:\n%s", en)
	require.Thatf(t, strings.Contains(zh, "等待回答") && strings.Contains(zh, "多选") && strings.Contains(zh, "Pick") && !(strings.Contains(zh, "Waiting")), "Chinese detail:\n%s", zh)
	// Status values are translated for display only; unknown ones stay raw.
	theme := config.Theme{Language: i18n.Chinese}
	require.That(t, StatusLabel(theme, "completed") == "已完成" && StatusLabel(theme, "custom_state") == "custom_state" && StatusLabel(config.Theme{}, "completed") == "completed", "status labels")
}
