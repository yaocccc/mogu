package drivertest

import (
	"context"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (f *Fake) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return k.Kind == f.cfg.Kind && k.Namespace == f.cfg.Namespace && slices.Contains(f.cfg.PublicHistory, r.Text)
}

func (f *Fake) PrefixBudget(ctx context.Context, _ string, in driver.Input) (int, error) {
	n := f.cfg.ContextBytes - len(in.Text)
	for _, i := range in.Images {
		n -= len(i.Data)
	}
	return n, ctx.Err()
}
