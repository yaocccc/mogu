package pi

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestPreviewThinkingCapabilities(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "models-store.json"), []byte(`{"p":{"models":[
		{"id":"plain","reasoning":true},
		{"id":"extended","reasoning":true,"thinkingLevelMap":{"off":null,"xhigh":"x","max":"m"}},
		{"id":"disabled","reasoning":true,"thinkingLevelMap":{"high":"h"}},
		{"id":"custom","reasoning":true,"thinkingLevelMap":{"xhigh":"x"}},
		{"id":"old","thinkingLevelMap":{"high":"h","low":"l","minimal":null}}
	]}}`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers":{"p":{
		"models":[{"id":"custom","thinkingLevelMap":{"high":"h"}}],
		"modelOverrides":{
			"extended":{"thinkingLevelMap":{"medium":null,"other":"unknown"}},
			"disabled":{"reasoning":false}
		}
	}}}`), 0600))
	cfg := ReadPreviewConfig(dir, t.TempDir())
	for id, want := range map[string][]string{
		"plain":    {"off", "minimal", "low", "medium", "high"},
		"extended": {"minimal", "low", "high", "xhigh", "max"},
		"disabled": {"off"},
		"custom":   {"off"},
		"old":      {"low", "high"},
		"unknown":  nil,
	} {
		if got := cfg.catalog[[2]string{"p", id}].SupportedThinkingLevels(); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", id, got, want)
		}
	}
}
