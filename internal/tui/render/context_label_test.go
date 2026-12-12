package render

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestContextLabel(t *testing.T) {
	percent, tokens := 12.34, 132000
	for _, tc := range []struct {
		name  string
		state proto.SessionMeta
		want  string
	}{
		{"known", proto.SessionMeta{Model: view.ModelInfo{ContextWindow: 1000000}, Stats: view.Stats{ContextPercent: &percent, ContextTokens: &tokens}}, "12.3% 132K/1M"},
		{"derived percent", proto.SessionMeta{Model: view.ModelInfo{ContextWindow: 1000000}, Stats: view.Stats{ContextTokens: &tokens}}, "13.2% 132K/1M"},
		// Unknown parts are left out, never shown as placeholders or zero.
		{"percent only", proto.SessionMeta{Stats: view.Stats{ContextPercent: &percent}}, "12.3%"},
		{"percent and window", proto.SessionMeta{Model: view.ModelInfo{ContextWindow: 1000000}, Stats: view.Stats{ContextPercent: &percent}}, "12.3%"},
		{"window only", proto.SessionMeta{Model: view.ModelInfo{ContextWindow: 1000000}}, ""},
		{"tokens without window", proto.SessionMeta{Stats: view.Stats{ContextTokens: &tokens}}, "132K tokens"},
		{"unknown", proto.SessionMeta{}, ""},
	} {
		if got := ContextLabel(tc.state); got != tc.want {
			t.Fatalf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
