package drivertest

import (
	"context"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (f *Fake) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	ok, _ := f.ExportRecord(k, r)
	return ok
}

func (f *Fake) ExportRecord(k driver.NativeKey, r driver.Record) (bool, bool) {
	return k.Kind == f.cfg.Kind && k.Namespace == f.cfg.Namespace && slices.Contains(f.cfg.PublicHistory, r.Text), false
}
func (f *Fake) PrefixBudget(ctx context.Context, _ string, in driver.Input) (int, error) {
	n := f.cfg.ContextBytes - len(in.Text)
	for _, i := range in.Images {
		n -= len(i.Data)
	}
	return n, ctx.Err()
}
func (f *Fake) RecoverReceipt(ctx context.Context, k driver.NativeKey, turn, id string) (driver.Receipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[k]
	if s == nil || id == "" || turn == "" || s.receipts[turn] != id {
		return driver.Receipt{}, driver.ErrHistory
	}
	return driver.Receipt{State: driver.Accepted, TurnID: turn, MessageID: id}, ctx.Err()
}
func (f *Fake) ReadAcceptedInput(ctx context.Context, k driver.NativeKey, rc driver.Receipt) (driver.History, driver.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var r driver.Record
	s := f.sessions[k]
	if s == nil || rc.State != driver.Accepted || rc.TurnID == "" || rc.MessageID == "" || s.receipts[rc.TurnID] != rc.MessageID {
		return driver.History{}, r, driver.ErrHistory
	}
	by := make(map[string]driver.Record, len(s.records))
	for _, v := range s.records {
		if _, dup := by[v.ID]; dup {
			return driver.History{}, r, driver.ErrHistory
		}
		by[v.ID] = v
	}
	r = by[rc.MessageID]
	if r.Role != "user" {
		return driver.History{}, driver.Record{}, driver.ErrHistory
	}
	h, e := fakeSpan(by, r.Parent, driver.Span{})
	if e == nil {
		e = ctx.Err()
	}
	return h, r, e
}
