package drivertest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (f *Fake) ReadHistory(ctx context.Context, key driver.NativeKey, span driver.Span) (driver.History, error) {
	if err := ctx.Err(); err != nil {
		return driver.History{}, err
	}
	f.mu.Lock()
	s := f.sessions[key]
	f.counts.HistoryReads++
	if s == nil {
		f.mu.Unlock()
		return driver.History{}, driver.ErrNotFound
	}
	s.reads++ // Seed replaces the slice and appends never modify its existing prefix.
	records, leaf, cwd := s.records, s.leaf, s.cwd
	f.mu.Unlock()
	byID := make(map[string]driver.Record, len(records))
	for _, r := range records {
		if _, dup := byID[r.ID]; dup || r.ID == "" {
			return driver.History{}, driver.ErrHistory
		}
		byID[r.ID] = r
	}
	return fakeSpan(byID, leaf, cwd, span)
}
func fakeSpan(byID map[string]driver.Record, leaf, cwd string, span driver.Span) (driver.History, error) {
	through := span.Through
	if through == "" {
		through = leaf
	}
	chain := []driver.Record{}
	for id := through; id != ""; {
		r, ok := byID[id]
		if !ok {
			return driver.History{}, driver.ErrHistory
		}
		chain = append(chain, r)
		if len(chain) > len(byID) {
			return driver.History{}, driver.ErrHistory
		}
		id = r.Parent
	}
	slices.Reverse(chain)
	// Prefix evidence includes the entire ancestor chain, even when only the
	// suffix is requested. Sibling edits and appends beyond Through are excluded.
	data, err := json.Marshal(chain)
	if err != nil {
		return driver.History{}, err
	}
	sum := sha256.Sum256(data)
	if span.After != "" {
		i := slices.IndexFunc(chain, func(r driver.Record) bool { return r.ID == span.After })
		if i < 0 {
			return driver.History{}, driver.ErrHistory
		}
		chain = chain[i+1:]
	}
	fp := hex.EncodeToString(sum[:])
	if span.Fingerprint != "" && (span.Through == "" || span.Fingerprint != fp) {
		return driver.History{}, driver.ErrHistory
	}
	return driver.History{Records: chain, Through: through, Fingerprint: fp, CWD: cwd}, nil
}
