package drivertest

import (
	"context"
	"errors"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"slices"
)

func cloneRows(rows []driver.RouteModel) []driver.RouteModel {
	r := slices.Clone(rows)
	for i := range r {
		r[i].Thinking = slices.Clone(r[i].Thinking)
	}
	return r
}
func cloneInput(in driver.Input) driver.Input {
	in.Images = slices.Clone(in.Images)
	if in.PrefixStart != nil {
		s := *in.PrefixStart
		in.PrefixStart = &s
	}
	return in
}
func (f *Fake) RouteScope() string { return f.cfg.Namespace }
func (f *Fake) RouteModels(ctx context.Context, _ string) ([]driver.RouteModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(f.cfg.RouteModels) > 0 {
		return cloneRows(f.cfg.RouteModels), nil
	}
	var r []driver.RouteModel
	for _, m := range f.cfg.Models {
		r = append(r, driver.RouteModel{Model: m})
	}
	return r, nil
}
func (b *binding) LiveModels(ctx context.Context) ([]driver.RouteModel, error) {
	return b.f.RouteModels(ctx, "")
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
	case "", "next", "steer", "followUp":
	default:
		return errors.New("unsupported input intent")
	}
	rows, _ := b.f.RouteModels(context.Background(), "")
	for _, r := range rows {
		if r.ID == in.Model && r.Provider == in.Provider {
			if in.Thinking != "" && !slices.Contains(r.Thinking, in.Thinking) || len(in.Images) > 0 && !r.Images {
				return driver.ErrUnavailable
			}
			if len(b.active) > 0 {
				if in.Intent == "next" || b.s.model != in.Model || b.s.provider != in.Provider || in.Thinking != "" && b.s.thinking != in.Thinking {
					return driver.ErrBusy
				}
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
