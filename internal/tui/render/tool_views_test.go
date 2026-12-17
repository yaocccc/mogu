package render

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// ask_question has no dedicated card: its transcript card and details are the
// generic unknown-tool rendering of the same data under an equal-width name.
func TestAskQuestionRendersLikeUnknownTool(t *testing.T) {
	args := json.RawMessage(`{"questions":[{"question":"Pick one","options":["A","B"],"multiSelect":true}]}`)
	for _, fixture := range []view.Item{
		{ID: "q", Role: "tool", Running: true, Arguments: args},
		{ID: "q", Role: "tool", HasResult: true, Arguments: args, Details: json.RawMessage(`{"answers":[{"question":"Pick one","answer":["B"]}]}`), Text: "User answered: B"},
		{ID: "q", Role: "tool", HasResult: true, Error: true, Arguments: args, Text: "cancelled"},
	} {
		for _, opts := range []Options{{Width: 100}, {Width: 100, ExpandTools: true}, {Width: 40, ExpandTools: true}} {
			ask, other := fixture, fixture
			ask.ToolName, other.ToolName = "ask_question", "unknown_tool"
			got := strings.ReplaceAll(Transcript([]view.Item{ask}, testTheme(), opts).FullText(), "ask_question", "unknown_tool")
			want := Transcript([]view.Item{other}, testTheme(), opts).FullText()
			require.Thatf(t, got == want, "ask_question differs from unknown tool:\n%s\n---\n%s", got, want)
			require.Thatf(t, !opts.ExpandTools || strings.Contains(ansi.Strip(got), "Question"), "expanded card lacks the arguments: %s", got)
			gotDetail := strings.ReplaceAll(strings.Join(ToolResultRows(ask, testTheme(), opts.Width), "\n"), "ask_question", "unknown_tool")
			wantDetail := strings.Join(ToolResultRows(other, testTheme(), opts.Width), "\n")
			require.Thatf(t, gotDetail == wantDetail, "ask_question details differ:\n%s\n---\n%s", gotDetail, wantDetail)
		}
	}
}

// With no daemon view, JSON stays data. With one, only the projected blocks
// control the inspector, independently of the compact transcript card.
func TestProjectedDetailsAndRawFallback(t *testing.T) {
	for _, name := range []string{"ask_question", "update_plan", "web_search", "fetch_content", "source_check", "get_search_content", "web_enable", "obs_recall", "review"} {
		t.Run(name, func(t *testing.T) {
			item := view.Item{ID: "sample", Role: "tool", ToolName: name, HasResult: true, Text: "native result", Arguments: json.RawMessage(`{"question":"Pick one","options":["A","B"]}`), Details: json.RawMessage(`{"extra":"original"}`)}
			plain := strings.Join(ToolResultRows(item, testTheme(), 80), "\n")
			require.That(t, strings.Contains(plain, "original") && strings.Contains(plain, "native result"), plain)
			opts := Options{Width: 100, ExpandTools: true}
			before := Transcript([]view.Item{item}, testTheme(), opts)
			item.Display = &view.ToolDisplay{Plugin: "@host", Detail: []view.DisplayBlock{{Kind: "heading", Text: "Projected"}, {Kind: "text", Text: "body"}}}
			after := Transcript([]view.Item{item}, testTheme(), opts)
			require.That(t, before.FullText() == after.FullText(), "detail-only display replaced compact card")
			projected := ansi.Strip(strings.Join(ToolResultRows(item, testTheme(), 80), "\n"))
			require.That(t, strings.Contains(projected, "Projected") && strings.Contains(projected, "body") && !strings.Contains(projected, "original"), projected)
			raw := strings.Join(DisplayDetail(item, testTheme(), 80, nil, true).Lines, "\n")
			require.That(t, strings.Contains(raw, "Pick one") && strings.Contains(raw, "original") && strings.Contains(raw, "native result"), raw)
		})
	}
}

// Core views render extension tools generically rather than recognize their
// names; daemon-projected displays own any specialized presentation.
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
			require.Thatf(t, err != nil || !names[value], "%s recognizes extension %q instead of rendering it generically", fset.Position(literal.Pos()), value)
			return true
		})
	}
}
