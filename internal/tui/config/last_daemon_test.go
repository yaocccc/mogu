package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func TestLastDaemonIdentity(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	path := filepath.Join(dir, "tui.json")
	if key, err := LastDaemon(); err != nil || key != "" {
		t.Fatalf("initial %q %v", key, err)
	}
	if err := os.WriteFile(path, []byte(`{"other":"keep"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"wss://user:secret@daemon.example/ws", "wss://daemon.example/ws?token=secret", "wss://daemon.example/ws#secret"} {
		if err := SaveLastDaemon(raw, false); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe address accepted or echoed")
		}
	}
	if err := SaveLastDaemon("WSS://DAEMON.Example/", false); err != nil {
		t.Fatal(err)
	}
	if key, err := LastDaemon(); err != nil || key != "wss://daemon.example/ws" {
		t.Fatalf("canonical key %q %v", key, err)
	}
	if err := SaveLastDaemon("ws://127.0.0.1:9999/ws", true); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "9999") || !strings.Contains(string(b), `"keep"`) {
		t.Fatalf("local state: %s %v", b, err)
	}
	if key, err := LastDaemon(); err != nil || key != LocalDaemonAliasKey {
		t.Fatalf("local %q %v", key, err)
	}
	if err := os.WriteFile(path, []byte(`{"lastDaemon":"wss://daemon.example/ws?token=secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if key, err := LastDaemon(); key != "" || err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("unsafe stored address accepted or echoed")
	}
	if err := os.WriteFile(path, []byte(`null`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveLastDaemon("", true); err == nil {
		t.Fatal("null preferences overwritten")
	}
}
