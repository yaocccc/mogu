// Ported from pi-goui internal/extensions/toolrender/views_test.go.

package toolviews_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/toolviews"
	"github.com/yaocccc/mogu/internal/view"
)

func TestViewsAreOptInAndNativeToolsRemainNative(t *testing.T) {
	tools := toolviews.New()
	require.That(t, tools != toolviews.New(), "providers must have independent identity")
	question := view.Item{ID: "q", Role: "tool", ToolName: "ask_question", HasResult: true, Arguments: json.RawMessage(`{"question":"CHOOSE_LANGUAGE","options":["Go","TS"]}`)}
	plain := strings.Join(render.ToolResultRows(question, config.Theme{}, 80), "\n")
	rich := strings.Join(render.ToolResultRows(question, config.Theme{}, 80, tools), "\n")
	require.Thatf(t, strings.Contains(rich, "Question\nCHOOSE_LANGUAGE") && rich != plain, "provider not explicitly installed: plain=%q rich=%q", plain, rich)
	for _, name := range []string{"read", "write", "edit", "bash", "codemode"} {
		item := view.Item{ID: "native", Role: "tool", ToolName: name, HasResult: true, Text: "NATIVE_RESULT", Arguments: json.RawMessage(`{"code":"1 + 1","command":"printf ok","path":"sample.txt"}`)}
		with, without := render.ToolResultRows(item, config.Theme{}, 80, tools), render.ToolResultRows(item, config.Theme{}, 80)
		require.Thatf(t, reflect.DeepEqual(with, without), "%s was overridden: %v != %v", name, with, without)
	}
}
