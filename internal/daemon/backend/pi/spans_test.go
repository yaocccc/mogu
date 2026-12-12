//go:build unix

package pi

import (
	"context"
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiBatchSpans(t *testing.T) {
	f := setup(t)
	lines := []any{hdr(f.k.ID, f.cwd), rec("a", "", "a"), rec("b", "a", "b"), rec("c", "b", "c"), rec("other", "a", "sibling")}
	write(t, f.file, lines...)
	spans := []driver.Span{{Through: "a"}, {After: "a", Through: "c"}, {After: "a", Through: "other"}}
	rows, e := driver.ReadSpans(t.Context(), f.d, f.k, spans)
	require.That(t, e == nil && len(rows) == 3, rows, e)
	for i := range rows {
		spans[i].Fingerprint = rows[i].Fingerprint
	}
	rich, e := f.d.ReadProjectedSpans(t.Context(), f.k, spans, session.SnapshotPreparation{})
	require.That(t, e == nil && len(rich) == 3 && rich[1].Items[0].Text == "b" && rich[1].Items[1].Text == "c" && rich[2].Items[0].Text == "sibling", rich, e)
	lines[1] = rec("a", "", "edited ancestor")
	write(t, f.file, lines...)
	if rows, e := f.d.ReadSpans(t.Context(), f.k, spans); rows != nil || !errors.Is(e, driver.ErrHistory) {
		t.Fatal(rows, e)
	}
}

func TestMultiBackendPiIdleEvidence(t *testing.T) {
	for _, tc := range []struct {
		mode          string
		idle, invalid bool
	}{{"", true, false}, {"worker", true, false}, {"busy", false, false}, {"malformed", false, true}, {"unavailable", false, true}} {
		t.Run(tc.mode, func(t *testing.T) {
			f := setup(t)
			t.Setenv("MOGU_TEST_BRIDGE", tc.mode)
			b, e := f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1})
			require.NoError(t, e)
			defer b.Close()
			ok, e := b.(interface {
				ConfirmIdle(context.Context) (bool, error)
			}).ConfirmIdle(t.Context())
			require.That(t, ok == tc.idle && (e != nil) == tc.invalid, ok, e)
		})
	}
}
