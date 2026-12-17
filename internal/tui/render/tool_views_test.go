package render

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/view"
)

func TestTranscriptProviderIdentityInvalidatesCache(t *testing.T) {
	makeProvider := func(marker string) *ToolViews {
		return &ToolViews{
			Layout: func(_ extensionapi.CardHost, item view.Item, _ config.Theme, _ extensionapi.CardOptions, _ int) ([]string, []extensionapi.Block, bool) {
				return []string{marker}, []extensionapi.Block{{ID: item.ID, Role: item.Role, Start: 0, End: 1}}, true
			}}
	}
	items := []view.Item{{ID: "tool", Role: "tool", ToolName: "sample", HasResult: true, Text: "GENERIC_RESULT"}}
	opts := Options{Width: 80, ExpandTools: true, Tools: makeProvider("PROVIDER_ONE")}
	var cache TranscriptCache
	first := cache.Transcript(items, testTheme(), opts)
	require.That(t, strings.Contains(first.FullText(), "PROVIDER_ONE"), first.FullText())
	opts.Tools = makeProvider("PROVIDER_TWO")
	second := cache.Transcript(items, testTheme(), opts)
	require.That(t, !strings.Contains(second.FullText(), "PROVIDER_ONE") && strings.Contains(second.FullText(), "PROVIDER_TWO"), second.FullText())
	opts.Tools = nil
	fallback := cache.Transcript(items, testTheme(), opts)
	require.That(t, !strings.Contains(fallback.FullText(), "PROVIDER_") && strings.Contains(fallback.FullText(), "GENERIC_RESULT"), fallback.FullText())
}

func TestEmptyToolProviderPreservesGenericFallback(t *testing.T) {
	item := view.Item{ID: "tool", Role: "tool", ToolName: "sample", HasResult: true, Text: "GENERIC_RESULT"}
	opts := Options{Width: 80, ExpandTools: true}
	plain := Transcript([]view.Item{item}, testTheme(), opts)
	opts.Tools = &ToolViews{}
	got := Transcript([]view.Item{item}, testTheme(), opts)
	require.Thatf(t, got.FullText() == plain.FullText(), "empty provider changed transcript: %s", got.FullText())
	if got, want := strings.Join(ToolResultRows(item, testTheme(), 80, &ToolViews{}), "\n"), strings.Join(ToolResultRows(item, testTheme(), 80), "\n"); got != want {
		t.Fatalf("empty provider changed detail: %s", got)
	}
}

// Core views consume injected policy/results rather than recognize extension
// names. Assembly lives outside this package; no compatibility routes remain.
func TestCoreToolViewsDoNotRecognizeThirdPartyNames(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	names := map[string]bool{
		"worker": true, "ask_question": true, "update_plan": true, "obs_recall": true,
		"web_search": true, "fetch_content": true, "source_check": true,
		"get_search_content": true, "web_enable": true,
	}
	for _, entry := range entries {
		path := entry.Name()
		if entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(literal.Value)
			require.Thatf(t, err != nil || !names[value], "%s recognizes extension %q instead of using adapter policy", fset.Position(literal.Pos()), value)
			return true
		})
	}
}
