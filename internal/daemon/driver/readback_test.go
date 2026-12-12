package driver

import (
	"context"
	"testing"
)

func TestAwaitReadback(t *testing.T) {
	n := 0
	if e := AwaitReadback(t.Context(), func() error {
		n++
		if n == 1 {
			return ErrNotFound
		}
		return nil
	}); e != nil || n != 2 {
		t.Fatal(n, e)
	}
	n = 0
	if e := AwaitReadback(t.Context(), func() error { n++; return ErrHistory }); e != ErrHistory || n != 1 {
		t.Fatal(n, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	n = 0
	if e := AwaitReadback(ctx, func() error { n++; cancel(); return ErrUnavailable }); e != context.Canceled || n != 1 {
		t.Fatal(n, e)
	}
}
