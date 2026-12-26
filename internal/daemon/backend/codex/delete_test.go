//go:build unix

package codex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const notLoaded = `{"readError":{"code":-32600,"message":"thread not loaded: {id}"}}`

// A thread confirmed absent may never be deleted natively, and a missing
// thread is never success outside the explicit missing-confirmation modes.
func TestDeletionMissingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    driver.DeletionMode
		missing bool
	}{
		{"reappears before remove", driver.DeleteOrConfirmMissing, true},
		{"confirm missing but present", driver.ConfirmMissingOnly, false},
		{"existing mode missing", driver.DeleteExisting, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := setup(t)
			b := r.open(t, nil)
			k := b.Source().Key
			require.NoError(t, b.Close())
			file := filepath.Join(r.home, "fixture-threads", k.ID+".json")
			saved, err := os.ReadFile(file)
			require.NoError(t, err)
			if tc.missing {
				require.NoError(t, os.Remove(file))
				r.config(t, notLoaded)
			}
			ran := false
			err = r.d.WithDeletion(t.Context(), k, r.cwd, tc.mode, func(remove func() error, missing bool) error {
				require.That(t, missing == tc.missing, "unexpected missing flag", missing)
				ran = true
				// The thread reappears between preparation and removal.
				require.NoError(t, os.WriteFile(file, saved, 0600))
				r.config(t, `{}`)
				return remove()
			})
			require.That(t, err != nil, "deletion accepted")
			require.That(t, ran == (tc.mode == driver.DeleteOrConfirmMissing), "unexpected preparation", ran)
			require.That(t, r.count(t, "thread/delete") == 0, "native delete issued")
			if ran || !tc.missing {
				_, statErr := os.Stat(file)
				require.NoError(t, statErr)
			}
		})
	}
}
