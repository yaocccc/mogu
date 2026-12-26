package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

var testFormat = indexFormat{backend.IndexFormat()}

func TestUnreadableReservationStopsReopen(t *testing.T) {
	t.Parallel()
	for _, statement := range []string{
		"UPDATE operations SET reserved_key='unsupported:location' WHERE kind='create'",
		`UPDATE operations SET reserved_key='["pi","/store","original",":sub/a:b.jsonl"]' WHERE kind='create'`,
		"UPDATE operations SET native_receipt='unsupported:lease'",
	} {
		ctx := t.Context()
		state := filepath.Join(t.TempDir(), "state")
		s := testStore(t, state)
		i, _ := draftEvidence()
		_, err := s.BeginCreate(ctx, i)
		require.NoError(t, err)
		_, err = s.db.ExecContext(ctx, statement)
		require.NoError(t, err)
		require.NoError(t, s.Close())
		if reopened, err := Open(state, testFormat.IndexFormat); err == nil {
			reopened.Close()
			t.Errorf("opened with unreadable reservation after %s", statement)
		}
	}
}

func TestLocatorConflictRejectsMalformedMember(t *testing.T) {
	t.Parallel()
	s := testStore(t, "")
	i, m := draftEvidence()
	m.Key.Discriminator = ":other.jsonl"
	observe(t, s, i.Instance, m)
	_, err := s.BeginCreate(t.Context(), i)
	require.That(t, errors.Is(err, ErrConflict), "granted path despite malformed member", err)
}

func TestReplacementRequiresPinnedRoot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	i, old := draftEvidence()
	observe(t, s, i.Instance, old)
	next := old
	next.Key.Discriminator = "2.b:" + i.ReservedPath
	token, err := s.BeginScan(ctx, i.Instance, i.Namespace)
	require.NoError(t, err)
	_, _, err = s.ObserveScan(ctx, token, next)
	require.NoError(t, err)
	require.NoError(t, s.FinishScan(ctx, token, true))
	err = s.checkAbsent(ctx, token, reviewProbe(func(_ context.Context, k driver.NativeKey) error {
		if k == old.Key {
			return driver.ErrHistory
		}
		return nil
	}), func() { t.Fatal("published replacement without root pin") })
	require.That(t, errors.Is(err, driver.ErrHistory), err)
}

func TestMissingCodecCannotBypassLiveFence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	other, err := Open(state, driver.NewIndexFormat(nil))
	require.NoError(t, err)
	defer other.Close()
	s := testStore(t, state)
	i, m := draftEvidence()
	_, err = s.BeginCreate(ctx, i)
	require.NoError(t, err)
	_, _, err = other.Observe(ctx, "other", m)
	require.That(t, errors.Is(err, ErrConflict), "unfenced discovery", err)
	i.OperationID, i.Reserved, i.ReservedPath = "overlap", &m.Key, ""
	d, err := other.BeginCreate(ctx, i)
	require.That(t, errors.Is(err, ErrConflict) && !d.Dispatch, "missing codec allowed conflicting dispatch", d, err)
}
