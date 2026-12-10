package endpoint

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

// Records list every listen address; records of older daemons (url only)
// still read, and a record with only urls gets its url filled in.
func TestEndpointURLs(t *testing.T) {
	dir := t.TempDir()
	multi := proto.Endpoint{PID: 7, URL: "ws://127.0.0.1:8765/ws", URLs: []string{"ws://192.168.1.5:8765/ws", "ws://127.0.0.1:8765/ws"}}
	if err := Write(dir, multi); err != nil {
		t.Fatal(err)
	}
	e, err := Read(dir)
	if err != nil || e.URL != multi.URL || !slices.Equal(URLs(e), multi.URLs) {
		t.Fatalf("multi %+v %v", e, err)
	}
	if err := os.WriteFile(filepath.Join(dir, proto.EndpointFile), []byte(`{"pid":1,"url":"ws://127.0.0.1:1/ws","token":"t"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if e, err = Read(dir); err != nil || !slices.Equal(URLs(e), []string{"ws://127.0.0.1:1/ws"}) {
		t.Fatalf("old record %+v %v", e, err)
	}
	if err := os.WriteFile(filepath.Join(dir, proto.EndpointFile), []byte(`{"pid":1,"urls":["","ws://10.0.0.2:1/ws"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if e, err = Read(dir); err != nil || !slices.Equal(URLs(e), []string{"ws://10.0.0.2:1/ws"}) {
		t.Fatalf("urls only %+v %v", e, err)
	}
}

func TestStateDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(proto.EnvStateDir, "")
	dir, err := StateDir()
	if want := filepath.Join(home, ".config", "mogu"); err != nil || dir != want {
		t.Fatalf("default = %q, %v; want %q", dir, err, want)
	}
	if _, err := os.Lstat(filepath.Join(home, ".config")); !os.IsNotExist(err) {
		t.Fatalf("StateDir created files: %v", err)
	}

	custom := filepath.Join(home, "custom")
	t.Setenv(proto.EnvStateDir, custom)
	if dir, err = StateDir(); err != nil || dir != custom {
		t.Fatalf("override = %q, %v; want %q", dir, err, custom)
	}
	if _, err := os.Lstat(custom); !os.IsNotExist(err) {
		t.Fatalf("StateDir created the override: %v", err)
	}

	// A relative override becomes absolute.
	t.Chdir(home)
	t.Setenv(proto.EnvStateDir, "rel")
	if dir, err = StateDir(); err != nil || dir != filepath.Join(home, "rel") {
		t.Fatalf("relative override = %q, %v", dir, err)
	}
}
