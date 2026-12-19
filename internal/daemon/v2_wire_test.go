//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestV2BaselineWire(t *testing.T) {
	f := setup(t, 0)
	writeJSON(t, filepath.Join(f.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model"}}}}})
	w := f.connect(t)
	preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	require.That(t, len(preview.Routes) > 0, "missing routes before client.enableFeatures")
	w.fails(proto.CodeBadRequest, proto.MethodSessionNew, proto.SessionNewParams{Cwd: f.root})
	w.call(proto.MethodSessionNew, proto.SessionNewParams{RouteID: preview.Routes[0].RouteID, CreationID: "v2-draft", Cwd: f.root}, nil)
	for _, method := range []string{"session.prompt", "session.setModel", "session.setThinking", "session.thinkingLevels", "plugins.setUsageSource"} {
		w.fails(proto.CodeUnknownMethod, method, nil)
	}
	path := filepath.Join(f.agent, "sessions", "--window--", "v2.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	data := fmt.Sprintf(`{"type":"session","version":3,"id":"v2-window","cwd":%q}
{"type":"message","id":"m","message":{"role":"user","content":[{"type":"text","text":%q}]}}
`, f.root, strings.Repeat("x", 80<<10))
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{File: path})
	snap := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: opened.Session.Session})
	require.That(t, len(snap.Items) > 0 && snap.Items[0].DeferredBytes > 0, "unbounded default subscription")
	enabled := callResult[proto.ClientFeatures](w, proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{"future"}})
	require.That(t, enabled.Features != nil && len(enabled.Features) == 0, "client.enableFeatures must return features: []")
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, info.Features != nil && len(info.Features) == 0, "daemon.info must include features: []")
}
