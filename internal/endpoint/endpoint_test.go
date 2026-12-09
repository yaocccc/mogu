package endpoint

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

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
