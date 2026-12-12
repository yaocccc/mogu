//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) == "fixture.json" {
		f, err := os.CreateTemp(filepath.Dir(path), ".fixture-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.Remove(f.Name())
		_, err = f.Write(b)
		closeErr := f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		if err := os.Rename(f.Name(), path); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

// models.preview and cold views read display hints from settings, the model
// registry and history. They never start Pi or return credentials.
func TestModelsPreviewWithoutPi(t *testing.T) {
	f := setup(t, 0)
	writeJSON(t, filepath.Join(f.agent, "settings.json"), map[string]any{
		"defaultProvider": "test", "defaultModel": "fixture-model", "defaultThinkingLevel": "low",
		"enabledModels": []string{"test/*"},
	})
	// Project settings override the agent's.
	writeJSON(t, filepath.Join(f.root, ".pi", "settings.json"), map[string]any{"defaultThinkingLevel": "high"})
	writeJSON(t, filepath.Join(f.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{
		"apiKey": "SECRET-KEY", "baseUrl": "https://user:SECRET-PASS@example.test/v1", "headers": map[string]any{"Authorization": "SECRET-HEADER"},
		"models": []any{
			map[string]any{"id": "fixture-model", "name": "Fixture Model", "contextWindow": 1000, "thinkingLevelMap": map[string]any{"xhigh": "x", "minimal": nil, "low": "l"}},
			map[string]any{"id": "other", "name": "Other", "contextWindow": 2000},
		},
	}}})
	writeJSON(t, filepath.Join(f.agent, "models-store.json"), map[string]any{
		"test":  map[string]any{"models": []any{map[string]any{"id": "stored", "thinkingLevelMap": map[string]any{"high": "h"}}}},
		"other": map[string]any{"models": []any{map[string]any{"id": "unscoped"}}},
	})
	a := f.connect(t)
	id := a.send(proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	for {
		if _, ok := a.replies[id]; ok {
			break
		}
		a.read()
	}
	raw := string(a.replies[id].Result)
	if strings.Contains(raw, "SECRET") || strings.Contains(raw, "baseUrl") {
		t.Fatalf("credentials or base URL leaked: %s", raw)
	}
	var draft proto.ModelsPreviewResult
	if e := a.wait(id, &draft); e != nil {
		t.Fatal(e)
	}
	want := proto.ModelsPreviewResult{
		Current:  view.ModelInfo{ID: "fixture-model", Name: "Fixture Model", Provider: "test", ContextWindow: 1000},
		Thinking: "high",
		Models: []proto.ModelPreview{
			{ModelInfo: view.ModelInfo{ID: "fixture-model", Name: "Fixture Model", Provider: "test", ContextWindow: 1000}, Levels: []string{"low", "high", "xhigh"}},
			{ModelInfo: view.ModelInfo{ID: "other", Name: "Other", Provider: "test", ContextWindow: 2000}},
			{ModelInfo: view.ModelInfo{ID: "stored", Provider: "test"}, Levels: []string{"high"}},
		},
		// The whole local catalog, for the all-models view.
		Available: []proto.ModelPreview{
			{ModelInfo: view.ModelInfo{ID: "fixture-model", Name: "Fixture Model", Provider: "test", ContextWindow: 1000}, Levels: []string{"low", "high", "xhigh"}},
			{ModelInfo: view.ModelInfo{ID: "other", Name: "Other", Provider: "test", ContextWindow: 2000}},
			{ModelInfo: view.ModelInfo{ID: "stored", Provider: "test"}, Levels: []string{"high"}},
			{ModelInfo: view.ModelInfo{ID: "unscoped", Provider: "other"}},
		},
	}
	if !reflect.DeepEqual(draft, want) {
		t.Fatalf("draft preview\n got %s\nwant %s", stringify(draft), stringify(want))
	}
	// History records the model of its last answer and its thinking level.
	file := filepath.Join(f.agent, "sessions", "--preview--", "s.jsonl")
	lines := []any{
		map[string]any{"type": "session", "version": 3, "id": "preview-id", "cwd": f.root, "timestamp": "2026-01-01T00:00:00Z"},
		map[string]any{"type": "message", "id": "u", "parentId": nil, "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "hi"}}, "timestamp": 1}},
		map[string]any{"type": "message", "id": "r", "parentId": "u", "message": map[string]any{"role": "assistant", "provider": "test", "model": "other", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": "yo"}}, "timestamp": 2}},
		map[string]any{"type": "thinking_level_change", "id": "t", "parentId": "r", "thinkingLevel": "minimal"},
	}
	var body []byte
	for _, l := range lines {
		b, _ := json.Marshal(l)
		body = append(append(body, b...), '\n')
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	var hist proto.ModelsPreviewResult
	a.call(proto.MethodModelsPreview, proto.ModelsPreviewParams{File: file}, &hist)
	other := view.ModelInfo{ID: "other", Name: "Other", Provider: "test", ContextWindow: 2000}
	if hist.Current != other || hist.Thinking != "minimal" || len(hist.Models) != 3 || !reflect.DeepEqual(hist.Models[1], proto.ModelPreview{ModelInfo: other, Levels: []string{"minimal"}}) {
		t.Fatalf("history preview: %s", stringify(hist))
	}
	var opened proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: file}, &opened)
	cold := a.snapshot(opened.Session.Session)
	if cold.Meta.Model != other || cold.Meta.Thinking != "minimal" || cold.Meta.Stats.ContextWindow != 2000 {
		t.Fatalf("cold view model: %+v %q", cold.Meta.Model, cold.Meta.Thinking)
	}
	a.fails(proto.CodeBadRequest, proto.MethodModelsPreview, proto.ModelsPreviewParams{File: "/elsewhere/s.jsonl"})
	a.fails(proto.CodeNotFound, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: "/does/not/exist"})
	if _, err := os.Stat(filepath.Join(f.root, "wire.jsonl")); !os.IsNotExist(err) {
		t.Fatal("a preview started Pi")
	}
	// Without a scope only the current model is known; nothing is guessed.
	writeJSON(t, filepath.Join(f.agent, "settings.json"), map[string]any{})
	if err := os.Remove(filepath.Join(f.root, ".pi", "settings.json")); err != nil {
		t.Fatal(err)
	}
	var none proto.ModelsPreviewResult
	a.call(proto.MethodModelsPreview, proto.ModelsPreviewParams{}, &none)
	if none.Current != (view.ModelInfo{}) || none.Thinking != "" || len(none.Models) != 0 {
		t.Fatalf("guessed: %s", stringify(none))
	}
}
