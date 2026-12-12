package drivertest

import (
	"context"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (f *Fake) HistoryReads(key driver.NativeKey) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.sessions[key]; s != nil {
		return s.reads
	}
	return 0
}

// AppendAssistant persists a native response, independently of its terminal
// event. The turn must belong to this writer and still be active.
func (f *Fake) AppendAssistant(key driver.NativeKey, turnID, itemID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[key]
	if s == nil || s.writer == nil {
		return driver.ErrClosed
	}
	if !s.writer.active[turnID] || itemID == "" || slices.ContainsFunc(s.records, func(r driver.Record) bool { return r.ID == itemID }) {
		return driver.ErrHistory
	}
	s.records = append(s.records, driver.Record{ID: itemID, Parent: s.leaf, Role: "assistant", Text: text})
	s.leaf = itemID
	return nil
}

func (b *binding) ConfirmIdle(ctx context.Context) (bool, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if b.s.writer != b {
		return false, driver.ErrClosed
	}
	return !b.uncertain && b.sending == 0 && len(b.active) == 0 && len(b.approvals) == 0, nil
}
func (b *binding) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	b.f.mu.Lock()
	if b.s.writer != b {
		b.f.mu.Unlock()
		return driver.History{}, driver.ErrClosed
	}
	end := b.s.leaf
	b.f.mu.Unlock()
	h, err := b.f.ReadHistory(ctx, b.source.Key, driver.Span{After: after, Through: end})
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	if b.s.writer != b {
		return driver.History{}, driver.ErrClosed
	}
	if err != nil {
		return driver.History{}, err
	}
	if h.Through != end || b.s.leaf != end {
		return driver.History{}, driver.ErrHistory
	}
	return h, nil
}
