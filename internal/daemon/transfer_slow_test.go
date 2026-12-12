//go:build linux

package daemon_test

import (
	"context"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"sync"
)

type delayedRelease struct {
	*captureRouteFake
	entered, proceed chan struct{}
	first, release   sync.Once
}

func newDelayedRelease(f *captureRouteFake) *delayedRelease {
	return &delayedRelease{captureRouteFake: f, entered: make(chan struct{}), proceed: make(chan struct{})}
}
func (f *delayedRelease) unblock() { f.release.Do(func() { close(f.proceed) }) }

type observableBinding interface {
	driver.Binding
	driver.LiveCatalog
	driver.LiveHistoryReader
	driver.WriteBarrier
	ConfirmIdle(context.Context) (bool, error)
}
type slowBinding struct {
	observableBinding
	pause func()
}

func (f *delayedRelease) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, e := f.captureRouteFake.Open(ctx, req)
	if e != nil {
		return b, e
	}
	return &slowBinding{b.(observableBinding), func() { f.first.Do(func() { close(f.entered); <-f.proceed }) }}, nil
}
func (b *slowBinding) Close() error { b.pause(); return b.observableBinding.Close() }
