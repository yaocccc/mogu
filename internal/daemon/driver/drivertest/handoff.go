package drivertest

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (f *Fake) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return k.Kind == f.cfg.Kind && k.Namespace == f.cfg.Namespace && slices.Contains(f.cfg.PublicHistory, r.Text)
}
