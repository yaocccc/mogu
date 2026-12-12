// Ported from pi-goui internal/extensions/toolrender/detail/web_enable_test.go.

package detail_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestWebEnableRecordedCapabilities(t *testing.T) {
	details := decodeMap([]byte(`{"enabled":["web_search","中文😀 tool"],"unknown":{"count":9007199254740993123}}`))
	width := 40
	rows := renderAdapter(t, "web_enable", view.Item{HasResult: true, Text: "Enabled: web_search, 中文😀 tool."}, nil, details, width, testHooks(t))
	got := strings.Join(rows, "\n")
	require.That(t, strings.Contains(got, "✓ web_search\n✓ 中文😀 tool") && !strings.Contains(got, "Enabled:"), got)
	require.That(t, details["unknown"] != nil, "discarded unknown metadata")
}

func TestWebEnableUnavailableMalformedAndNoSuccessAssumption(t *testing.T) {
	for _, width := range []int{1, 2, 20, 40, 60} {
		details := decodeMap([]byte(`{"unavailable":["fetch_content"],"missing":["source_check"],"enabled":[{"custom":true}],"error":"activation failed"}`))
		rows := renderAdapter(t, "web_enable", view.Item{Text: "\noriginal\n\n"}, nil, details, width, testHooks(t))
		got := strings.Join(rows, "\n")
		for _, want := range []string{"× fetch_content", "○ source_check", "custom: yes", "activation failed", "\noriginal\n\n"} {
			if !strings.Contains(got, want) {
				t.Errorf("width %d missing %q: %s", width, want, got)
			}
		}
	}
	width := 40
	rows := renderAdapter(t, "web_enable", view.Item{Running: true}, nil, map[string]any{}, width, testHooks(t))
	got := strings.Join(rows, "\n")
	require.That(t, !strings.Contains(got, "Enabled tools") && strings.Contains(got, "Enabling configured tools"), got)
}
