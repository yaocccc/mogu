package catalog

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type reviewProbe func(context.Context, driver.NativeKey) error

func TestScanDefersHiddenHistoryProbeUntilRestore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := &Store{format: testFormat, db: sql.OpenDB(indexConnector(":memory:"))}
	s.rd = s.db
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { s.Close() })
	require.NoError(t, s.initialize(ctx, "", true))
	m := native("ns", "empty", "/work")
	m.Key.Kind = "codex"
	row := observe(t, s, "cx", m)
	for _, hidden := range []bool{true, false} {
		require.NoError(t, s.Hide(ctx, row.ID, hidden))
		token, err := s.BeginScan(ctx, "cx", "ns")
		require.NoError(t, err)
		require.NoError(t, s.FinishScan(ctx, token, true))
		probes := 0
		err = s.checkAbsent(ctx, token, reviewProbe(func(context.Context, driver.NativeKey) error {
			probes++
			return context.DeadlineExceeded
		}), func() { t.Fatal("unverified availability change") })
		require.Thatf(t, !(hidden && (probes != 0 || err != nil)) && !(!hidden && (probes != 1 || !errors.Is(err, context.DeadlineExceeded))), "hidden=%v probes=%d err=%v", hidden, probes, err)
	}
}

func (p reviewProbe) ProbeMetadata(ctx context.Context, k driver.NativeKey) error { return p(ctx, k) }
func TestReviewReplacementRequiresCurrentProof(t *testing.T) {
	t.Parallel()
	for _, stale := range []bool{false, true} {
		s := testStore(t, "")
		ctx := t.Context()
		old := native("ns", "id", "/work")
		old.Key.Kind = "pi"
		old.Key.Discriminator = "old:x.jsonl"
		row := observe(t, s, "i", old)
		next := old
		next.Key.Discriminator = "new:x.jsonl"
		tok, err := s.BeginScan(ctx, "i", "ns")
		require.NoError(t, err)
		_, _, err = s.ObserveScan(ctx, tok, next)
		require.NoError(t, err)
		require.NoError(t, s.FinishScan(ctx, tok, true))
		hit := false
		err = s.checkAbsent(ctx, tok, reviewProbe(func(_ context.Context, k driver.NativeKey) error {
			if k == old.Key {
				return driver.ErrHistory
			}
			require.That(t, k == next.Key, k)
			hit = true
			if stale {
				_, e := s.BeginScan(ctx, "i", "ns")
				return e
			}
			return context.DeadlineExceeded
		}), func() { t.Fatal("unverified replacement published") })
		want := driver.ErrHistory
		if stale {
			want = ErrStaleScan
		}
		require.That(t, hit && errors.Is(err, want), stale, hit, err)
		cur, err := s.NativeRef(ctx, row.ID)
		require.That(t, err == nil && cur.Availability == "available" && cur.Key == old.Key, cur, err)
	}
}
