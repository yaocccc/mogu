package drivertest

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestIdleProofExcludesBinding(t *testing.T) {
	t.Parallel()
	for _, errProof := range []error{nil, driver.ErrBusy} {
		f := New(Config{IdleProofError: errProof})
		k := f.Seed("thread", "/cwd", "", nil)
		p, err := f.AcquireIdle(t.Context(), k)
		require.That(t, errors.Is(err, errProof), err)
		if err != nil {
			continue
		}
		resume := driver.OpenRequest{Resume: &k, CWD: "/cwd"}
		_, err = f.Open(t.Context(), resume)
		require.That(t, errors.Is(err, driver.ErrBusy), err)
		require.That(t, p.Check() == nil && p.Close() == nil && errors.Is(p.Check(), driver.ErrClosed), "bad proof lifecycle")
		b, err := f.Open(t.Context(), resume)
		require.NoError(t, err)
		defer b.Close()
		_, err = f.AcquireIdle(t.Context(), k)
		require.That(t, errors.Is(err, driver.ErrBusy), err)
	}
}
