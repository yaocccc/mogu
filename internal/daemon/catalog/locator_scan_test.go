package catalog

import (
	"context"
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// Only the targeted metadata probe can report absence or a mismatched
// object. A transient root failure can return the very same errors.
type transientRoot struct {
	namespace string
	err       error
}

func (r *transientRoot) DiscoveryNamespace() string { return r.namespace }
func (r *transientRoot) DiscoveryFingerprint(context.Context) (string, error) {
	if r.err != nil {
		err := r.err
		r.err = nil
		return "", err
	}
	return "root", nil
}

func TestLocatorReplacementEvidence(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"verified", "root-history", "root-not-found", "different-kind", "same-object", "alias", "positive", "removed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			i, old := draftEvidence()
			original := observe(t, s, i.Instance, old)
			next := old
			next.Key.ID = "different"
			next.Key.Discriminator = "2.b:" + i.ReservedPath
			root := &transientRoot{namespace: i.Namespace}
			switch mode {
			case "root-history":
				root.err = driver.ErrHistory
			case "root-not-found":
				root.err = driver.ErrNotFound
			case "different-kind":
				next.Key.Kind = "test"
			case "same-object":
				next.Key.Discriminator = old.Key.Discriminator
			case "alias":
				observe(t, s, "other", next)
				observe(t, s, i.Instance, next)
			}
			token, err := s.beginRootScan(ctx, driver.Instance{ID: i.Instance, Kind: i.Kind}, i.Namespace, "root")
			require.NoError(t, err)
			replacement, _, err := s.ObserveScan(ctx, token, next)
			require.NoError(t, err)
			require.NoError(t, s.FinishScan(ctx, token, true))
			probe := reviewProbe(func(_ context.Context, k driver.NativeKey) error {
				if k == old.Key {
					return driver.ErrHistory
				}
				require.That(t, k == next.Key, k)
				switch mode {
				case "positive":
					observe(t, s, "alias", old)
				case "removed":
					require.NoError(t, s.RecordNativeDeletion(ctx, replacement.ID, next.Key))
				}
				return nil
			})
			changed := false
			err = s.checkAbsent(ctx, token, rootedProbe{probe, root, "root"}, func() { changed = true })
			if mode == "verified" {
				require.NoError(t, err)
			} else if mode == "root-not-found" || mode == "root-history" {
				require.That(t, errors.Is(err, driver.ErrHistory) || errors.Is(err, driver.ErrNotFound), err)
			}
			m, err := s.CurrentMember(ctx, original.ID)
			require.NoError(t, err)
			want := "available"
			if mode == "verified" {
				want = "storage_changed"
			}
			require.That(t, changed == (mode == "verified") && m.Availability == want, changed, m)
		})
	}
}
