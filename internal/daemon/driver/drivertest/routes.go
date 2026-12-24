package drivertest

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func cloneRows(rows []driver.RouteModel) []driver.RouteModel {
	r := slices.Clone(rows)
	for i := range r {
		r[i].Thinking = slices.Clone(r[i].Thinking)
		r[i].SpeedTiers = maps.Clone(r[i].SpeedTiers)
	}
	return r
}
func cloneInput(in driver.Input) driver.Input {
	in.Images = slices.Clone(in.Images)
	return in
}
func (f *Fake) Namespace() string { return f.cfg.Namespace }
func (b *binding) LiveModels(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
	b.f.mu.Lock()
	closed := b.s.writer != b
	b.f.mu.Unlock()
	if closed {
		return nil, driver.ErrClosed
	}
	return b.f.Models(ctx, "")
}
func (f *Fake) Dispatches() []driver.Input {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := slices.Clone(f.dispatches)
	for i := range r {
		r[i] = cloneInput(r[i])
	}
	return r
}
func (b *binding) validateRoute(in driver.Input) error {
	if in.Model == "" && in.Provider == "" && in.Thinking == "" && in.Intent == "" && len(in.Images) == 0 {
		return nil
	}
	switch in.Intent {
	case "", "next", "steer":
	default:
		return errors.New("unsupported input intent")
	}
	rows, _ := b.f.Models(context.Background(), "")
	for _, r := range rows {
		if r.ID == in.Model && r.Provider == in.Provider {
			if in.Thinking != "" && !slices.Contains(r.Thinking, in.Thinking) || len(in.Images) > 0 && !r.Images {
				return driver.ErrUnavailable
			}
			if len(b.active) > 0 {
				if in.Intent != "steer" || b.s.model != in.Model || b.s.provider != in.Provider || b.s.thinking != in.Thinking {
					return driver.ErrBusy
				}
			} else if in.Intent == "steer" {
				return driver.ErrBusy
			}
			b.s.provider, b.s.model = in.Provider, in.Model
			if in.Thinking != "" {
				b.s.thinking = in.Thinking
			}
			return nil
		}
	}
	return driver.ErrUnavailable
}
