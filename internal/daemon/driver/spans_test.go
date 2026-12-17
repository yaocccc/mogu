package driver_test

import (
	"context"
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type singleReader struct{ n int }

func (r *singleReader) ReadHistory(_ context.Context, _ driver.NativeKey, s driver.Span) (driver.History, error) {
	r.n++
	return driver.History{Through: s.Through, Fingerprint: "fixture"}, nil
}
func TestMultiBackendSpanFallback(t *testing.T) {
	var r singleReader
	ctx := t.Context()
	key := driver.NativeKey{ID: "fixture"}
	spans := []driver.Span{{Through: "a", Fingerprint: "fixture"}, {After: "a", Through: "b", Fingerprint: "fixture"}}
	out, err := driver.ReadSpans(ctx, &r, key, spans)
	require.That(t, err == nil && len(out) == 2 && out[1].Through == "b" && r.n == 2, out, err, r.n)
	spans[1].Fingerprint = "stale"
	if out, err := driver.ReadSpans(ctx, &r, key, spans); out != nil || !errors.Is(err, driver.ErrHistory) {
		t.Fatal(out, err)
	}
	spans[1].Through = ""
	before := r.n
	if _, err := driver.ReadSpans(ctx, &r, key, spans); !errors.Is(err, driver.ErrHistory) || r.n != before {
		t.Fatal(err, r.n)
	}
}
