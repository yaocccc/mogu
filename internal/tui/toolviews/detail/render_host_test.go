// Ported from pi-goui internal/extensions/toolrender/detail/render_host_test.go.

package detail_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/tui/render/tooldetail"
	"github.com/yaocccc/mogu/internal/tui/toolviews"
	"github.com/yaocccc/mogu/internal/tui/toolviews/detail"
	"github.com/yaocccc/mogu/internal/view"
	"maps"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func testHooks(t *testing.T) tooldetail.Hooks {
	t.Helper()
	return tooldetail.Hooks{
		Line: func(text, color string, width int) []string {
			require.That(t, width >= 1, "nonpositive rendering width")
			return strings.Split(text, "\n")
		},
		Clean: func(s string) string { return s },
		CodeRows: func(source, path, language string, start, width int, theme config.Theme) []string {
			return []string{fmt.Sprintf("code:%s:%s:%d", path, language, start), source}
		},
		DiffRows:   func(diff string, width int, theme config.Theme) []string { return []string{diff} },
		DiffCounts: func(string) (int, int) { return 1, 1 },
	}
}

func renderDetailText(t *testing.T, item view.Item, width int) string {
	t.Helper()
	return strings.Join(tooldetail.Render(item, config.Theme{}, width, testHooks(t), toolviews.New().FullDetail), "\n")
}

func checkDetailWidths(t *testing.T, item view.Item, wantAt60 ...string) {
	t.Helper()
	hooks := testHooks(t)
	hooks.Line = func(text, _ string, width int) []string {
		return strings.Split(ansi.Hardwrap(text, width, true), "\n")
	}
	original := string(item.Details)
	provider := toolviews.New().FullDetail
	for _, width := range []int{3, 20, 30, 60} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			rows := tooldetail.Render(item, config.Theme{}, width, hooks, provider)
			for _, row := range rows {
				require.Thatf(t, ansi.StringWidth(row) <= width, "overflow: %q", row)
			}
			if width == 60 {
				got := strings.Join(rows, "\n")
				for _, want := range wantAt60 {
					require.Thatf(t, strings.Contains(got, want), "missing %q:\n%s", want, got)
				}
			}
			require.That(t, string(item.Details) == original, "rendering mutated source details")
		})
	}
}

func decodeMap(raw []byte) map[string]any {
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	_ = decoder.Decode(&value)
	return value
}
func copyMap(src map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, src)
	return out
}

// probe exercises consumption of caller-provided decoded maps separately from
// rendering. No formatting is imitated: output assertions use the real host.
func probe(width int, hooks tooldetail.Hooks) *detail.Renderer {
	rows := []string{}
	return detail.New(extensionapi.DetailHost{Width: width, Hooks: hooks, Rows: &rows,
		Line: func(string, string) {}, Heading: func(string) {}, Output: func(string) {},
		Value: func(any, string) {}, Field: func(m map[string]any, k, label string) { delete(m, k) },
		Scalar: func(v any) string { return fmt.Sprint(v) },
	})
}
func renderAdapter(t *testing.T, name string, item view.Item, args, details map[string]any, width int, hooks tooldetail.Hooks) []string {
	t.Helper()
	var err error
	item.ToolName = name
	if item.Arguments, err = json.Marshal(args); err != nil {
		t.Fatal(err)
	}
	if item.Details, err = json.Marshal(details); err != nil {
		t.Fatal(err)
	}
	require.Thatf(t, probe(width, hooks).Render(name, item, args, details), "adapter did not handle %q", name)
	return tooldetail.Render(item, config.Theme{}, width, hooks, toolviews.New().FullDetail)
}
