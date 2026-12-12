package pi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
)

func TestMultiBackendPiHandoffDisclosure(t *testing.T) {
	d := Driver{root: "fixture"}
	k := driver.NativeKey{Kind: "pi", Namespace: d.root}
	for _, tc := range []struct {
		role, text      string
		allow, required bool
	}{{"user", "Keep the existing API.", true, true}, {"assistant", "Tests pass.", true, false}, {"toolResult", "test output", false, false}, {"user", "API_KEY = example", false, true}, {"assistant", "ssh-ed25519 example", false, false}, {"user", "Secret follows", false, true}, {"assistant", "```text\nfull output\n```", false, false}} {
		a, r := d.ExportRecord(k, driver.Record{Role: tc.role, Text: tc.text})
		if a != tc.allow || r != tc.required {
			t.Fatalf("wrong disclosure classification for %s", tc.role)
		}
	}
}

func TestHandoffPiUncachedDefault(t *testing.T) {
	dir := t.TempDir()
	d := &Driver{cfg: Config{AgentDir: dir}}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"defaultProvider":"p","defaultModel":"new","enabledModels":["new"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models-store.json"), []byte(`{"p":{"models":[{"id":"old","contextWindow":1000000}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	model := driver.Input{Model: "new", Provider: "p", Text: "small input"}
	if n, err := d.PrefixBudget(t.Context(), dir, model); err != nil || n != handoff.DefaultBudget {
		t.Fatal(n, err)
	}
	model.Model = "old"
	if _, err := d.PrefixBudget(t.Context(), dir, model); err != handoff.Reason("handoff_model_unconfirmed") {
		t.Fatal("used disabled model", err)
	}
}
