// Package drivertest provides backend-neutral conformance checks and a programmable
// in-memory driver. It is test support; the daemon must not register it by default.
package drivertest

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Fixture must supply a private native session whose current leaf contains Text.
// Missing is a well-formed but absent native identity in the fixture namespace.
// Each invocation owns its storage and cleanup (including adapter processes).
// No test depends on a specific native ID format or transport.
type Fixture struct {
	Driver       driver.Driver
	Key, Missing driver.NativeKey
	CWD, Text    string
}

// RunContract exercises the same public behavior against every adapter fixture.
func RunContract(t *testing.T, fixture func(*testing.T) Fixture) {
	t.Helper()
	t.Run("cold-open-send-stop", func(t *testing.T) {
		f := fixture(t)
		ctx := t.Context()
		h, err := f.Driver.ReadHistory(ctx, f.Key, driver.Span{})
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Records) == 0 || h.Records[len(h.Records)-1].Text != f.Text {
			t.Fatal("seed leaf not visible")
		}
		b, err := f.Driver.Open(ctx, driver.OpenRequest{CWD: f.CWD, Resume: &f.Key, Epoch: 1})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := b.Close(); err != nil {
				t.Error(err)
			}
		})
		if b.Source().Key != f.Key || b.Source().Epoch != 1 {
			t.Fatal("wrong binding identity")
		}
		r, err := b.Send(ctx, driver.Input{OperationID: "contract-op", Text: "hello"})
		if err != nil || r.State != driver.Accepted {
			t.Fatalf("send: %v, %v", r.State, err)
		}
		if err := b.Stop(ctx); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("create-close", func(t *testing.T) {
		f := fixture(t)
		b, err := f.Driver.Open(t.Context(), driver.OpenRequest{CWD: f.CWD, Epoch: 2})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		if b.Source().Key == f.Key || b.Source().Key.ID == "" {
			t.Fatal("create did not allocate a new identity")
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		r, err := b.Send(t.Context(), driver.Input{OperationID: "closed-op", Text: "not sent"})
		if err == nil || r.State != driver.NotWritten {
			t.Fatalf("send after close: %v, %v", r.State, err)
		}
	})
	t.Run("missing-cold-session", func(t *testing.T) {
		f := fixture(t)
		_, err := f.Driver.ReadHistory(t.Context(), f.Missing, driver.Span{})
		if !errors.Is(err, driver.ErrNotFound) {
			t.Fatalf("missing session: %v", err)
		}
	})
}
