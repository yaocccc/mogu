// Ported from pi-goui internal/extensions/toolrender/cards/semantic_test.go.

package cards_test

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
	"strings"
	"testing"
)

func TestSemanticCommonAndUnknownTools(t *testing.T) {
	fixtures := []struct {
		item   view.Item
		wanted []string
	}{
		{visualItem("worker", map[string]any{"tasks": []any{map[string]any{"objective": "Run unit tests", "mode": "test"}}}, nil, `{"status":"completed","results":[{"task":"Unit tests","status":"passed"}]}`), []string{"✓ Run unit tests"}},
		{visualItem("ask_question", map[string]any{"question": "Pick one", "options": []string{"Alpha", "Beta"}}, nil, `{"value":"Beta"}`), []string{"◦ Pick one", "○ Alpha", "✓ Beta"}},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.item.ToolName, func(t *testing.T) {
			rows, handled := testCards().Detail(fixture.item, testTheme(), 120)
			require.That(t, handled, "extension card was not handled")
			text := strings.Join(rows, "\n")
			for _, want := range fixture.wanted {
				require.Thatf(t, strings.Contains(ansi.Strip(text), want), "missing %q in %s", want, text)
			}
			plain := ansi.Strip(text)
			require.Thatf(t, fixture.item.ToolName == "codemode" || !strings.ContainsAny(plain, "{}[]"), "protocol object dumped: %s", plain)
		})
	}
}
