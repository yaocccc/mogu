package driver

import (
	"context"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestAwaitReadback(t *testing.T) {
	t.Parallel()
	n := 0
	e := AwaitReadback(t.Context(), func() error {
		n++
		if n == 1 {
			return ErrNotFound
		}
		return nil
	})
	require.That(t, e == nil && n == 2, n, e)
	n = 0
	e = AwaitReadback(t.Context(), func() error { n++; return ErrHistory })
	require.That(t, e == ErrHistory && n == 1, n, e)
	ctx, cancel := context.WithCancel(t.Context())
	n = 0
	e = AwaitReadback(ctx, func() error { n++; cancel(); return ErrUnavailable })
	require.That(t, e == context.Canceled && n == 1, n, e)
}
