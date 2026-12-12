package driver_test

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendRegistry(t *testing.T) {
	m := driver.Model{Provider: "p", ID: "same", Name: "shared label"}
	a := drivertest.New(drivertest.Config{Models: []driver.Model{m}})
	b := drivertest.New(drivertest.Config{Models: []driver.Model{m}})
	x := driver.Instance{ID: "a", Kind: "fake", Label: "same", Health: driver.Ready, Driver: a, Capabilities: driver.Capabilities{Images: true}}
	y := driver.Instance{ID: "b", Kind: "fake", Label: "same", Driver: b}
	r, err := driver.NewRegistry(x, y)
	require.NoError(t, err)
	entries := r.Instances()
	require.Thatf(t, len(entries) == 2 && entries[0] == x && entries[1] == y, "bad instance list: %v", entries)
	entries[0].ID = "corrupt"
	for _, i := range []driver.Instance{x, y} {
		got, ok := r.Lookup(i.ID)
		require.That(t, ok && got == i, "lookup used label instead of instance id")
		models, err := got.Driver.Models(t.Context(), "workspace")
		require.Thatf(t, err == nil && len(models) == 1 && models[0] == m, "preview: %v, %v", models, err)
	}
	if _, err := r.Writer("unknown"); !errors.Is(err, driver.ErrUnknownInstance) {
		t.Fatal(err)
	}
	if _, err := r.Writer("b"); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatal("unknown health allowed execution", err)
	}
	require.NoError(t, r.SetHealth("b", driver.Ready, ""))
	if i, err := r.Writer("b"); err != nil || i.Driver != b || i.Capabilities.Images {
		t.Fatalf("wrong driver or inherited capabilities: %v", err)
	}
	require.NoError(t, r.SetHealth("a", driver.Unavailable, "offline"))
	if _, err := r.Writer("a"); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatal("unhealthy driver allowed execution", err)
	}
	if i, ok := r.Lookup("a"); !ok || i.HealthReason != "offline" || i.Driver != a {
		t.Fatal("missing read-only metadata after failure")
	}
	require.That(t, a.Counts().Opened == 0 && b.Counts().Opened == 0, "registry or preview started writer")
	if _, err := driver.NewRegistry(x, x); err == nil {
		t.Fatal("duplicate id accepted")
	}
	if _, err := driver.NewRegistry(driver.Instance{ID: "bad", Kind: "fake", Health: driver.Ready}); err == nil {
		t.Fatal("ready instance without adapter accepted")
	}
}
