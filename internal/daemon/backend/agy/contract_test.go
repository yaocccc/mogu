package agy_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
)

func fakeAgyBin(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve test path")
	}
	bin := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "tests", "fake_agy_acp.py")
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("missing fake_agy_acp.py at %s: %v", bin, err)
	}
	return bin
}

func TestDriverContract(t *testing.T) {
	bin := fakeAgyBin(t)
	drivertest.RunContract(t, func(t *testing.T) drivertest.Fixture {
		t.Helper()
		base := t.TempDir()
		root := filepath.Join(base, ".gemini", "antigravity-cli")
		cwd := filepath.Join(base, "work")
		if err := os.MkdirAll(cwd, 0o700); err != nil {
			t.Fatal(err)
		}
		d, err := agy.New(agy.Config{Bin: bin, Root: root})
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		// Seed one real native conversation through the adapter and close cleanly.
		b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
		if err != nil {
			t.Fatalf("seed open: %v", err)
		}
		seedKey := b.Source().Key
		if r, err := b.Send(ctx, driver.Input{OperationID: "seed-op", Text: "seed-turn"}); err != nil || r.State != driver.Accepted {
			_ = b.Close()
			t.Fatalf("seed send: state=%v err=%v", r.State, err)
		}
		if err := b.Close(); err != nil {
			t.Fatalf("seed close: %v", err)
		}

		missing := driver.NativeKey{Kind: "agy", Namespace: d.Namespace(), ID: "missing-session-id"}
		return drivertest.Fixture{
			Driver:  d,
			Key:     seedKey,
			Missing: missing,
			CWD:     cwd,
			Text:    "reply:gemini-4-neon:high:seed-turn",
			HoldAck: func(t *testing.T) (driver.Input, func()) {
				t.Helper()
				gate := filepath.Join(t.TempDir(), "release.gate")
				return driver.Input{
						OperationID: "barrier-op",
						Text:        "hold:" + gate,
					}, func() {
						_ = os.WriteFile(gate, []byte("ok"), 0o600)
					}
			},
		}
	})
}
