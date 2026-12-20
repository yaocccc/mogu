package pi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// cleanupBinding has never authenticated a native session. Stopping a run,
// publishing an identity, or exposing events here would target an unknown owner.
// Only Close is meaningful, even if the process itself is already gone.
type cleanupBinding struct {
	c      *rpc.Client
	epoch  uint64
	events chan driver.Event
}

func newCleanupBinding(c *rpc.Client, epoch uint64) *cleanupBinding {
	end := make(chan driver.Event)
	close(end)
	return &cleanupBinding{c: c, epoch: epoch, events: end}
}
func (b *cleanupBinding) Close() error                { return safeBindingError(b.c.Close()) }
func (b *cleanupBinding) Events() <-chan driver.Event { return b.events }
func (b *cleanupBinding) Source() driver.Source       { return driver.Source{Epoch: b.epoch} }
func (*cleanupBinding) Send(context.Context, driver.Input) (driver.Receipt, error) {
	return driver.Receipt{State: driver.NotWritten}, driver.ErrClosed
}
func (*cleanupBinding) Stop(context.Context) error { return driver.ErrClosed }

// A stable inode does not establish which session Pi currently considers active.
// A mismatched identity permanently disqualifies this acquisition, even if the
// subprocess subsequently starts reporting the expected name again.
type identityGuard struct {
	client        *rpc.Client
	path, id, cwd string
	disk          func() error
	drift         atomic.Bool
	selected      atomic.Value // last verified os.FileInfo, also readable during release
}

func (g *identityGuard) check(ctx context.Context) error { _, err := g.state(ctx); return err }
func (g *identityGuard) state(ctx context.Context) (json.RawMessage, error) {
	if g.drift.Load() {
		return nil, driver.ErrHistory
	}
	q, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := pirpc.State(q, g.client)
	if err != nil {
		return nil, safeBindingError(err)
	}
	var st struct{ SessionFile, SessionID, Cwd string }
	if json.Unmarshal(raw, &st) != nil || st.SessionFile != g.path || st.SessionID != g.id || st.Cwd != "" && (!filepath.IsAbs(st.Cwd) || filepath.Clean(st.Cwd) != g.cwd) {
		g.drift.Store(true)
		return nil, driver.ErrHistory
	}
	if err := g.disk(); err != nil {
		if errors.Is(err, driver.ErrHistory) || errors.Is(err, driver.ErrNotFound) {
			g.drift.Store(true)
		}
		return nil, err
	}
	if g.drift.Load() {
		return nil, driver.ErrHistory
	}
	return raw, q.Err()
}

type liveBinding struct {
	*binding
	d        *Driver
	cwd      string
	guard    *identityGuard
	reserved bool
}

// HistorySelection pins a lower bound for edits of a watched history.
// While a writer is present only use its authenticated observations.
func (d *Driver) HistorySelection(k driver.NativeKey) os.FileInfo {
	if v, ok := d.active.Load(k); ok {
		st, _ := v.(*liveBinding).guard.selected.Load().(os.FileInfo)
		return st
	}
	_, rel, err := d.locator(k)
	if err != nil || d.check(rel, false) != nil {
		return nil
	}
	st, err := os.Lstat(filepath.Join(d.root, rel))
	if err != nil || !st.Mode().IsRegular() || !d.matches(k, rel, k.ID, st) {
		return nil
	}
	return st
}

func (b *liveBinding) Close() error {
	err := b.binding.Close()
	b.d.active.CompareAndDelete(b.src.Key, b)
	return err
}

// Only the reserved, still-active writer may attest an unpersisted empty root.
func (b *liveBinding) emptyRoot() (driver.History, error) {
	if !b.reserved {
		return driver.History{}, driver.ErrHistory
	}
	st, e := os.Lstat(b.guard.path)
	if e != nil || st.Size() != 0 {
		return driver.History{}, driver.ErrHistory
	}
	return driver.History{Fingerprint: session.RootFingerprint(session.Header{ID: b.src.Key.ID, Cwd: b.cwd})}, nil
}

// PluginSnapshot brackets the read with the same session identity checks as
// other live reads. Never return native rejection text across the binding.
func (b *liveBinding) PluginSnapshot(ctx context.Context, pluginID string) (json.RawMessage, error) {
	if err := b.check(ctx); err != nil {
		return nil, err
	}
	if err := b.verify(ctx); err != nil {
		return nil, err
	}
	raw, err := b.c.PluginSnapshot(ctx, pluginID)
	if err != nil {
		return nil, safeBindingError(err)
	}
	if err := b.verify(ctx); err != nil {
		return nil, err
	}
	if err := b.check(ctx); err != nil {
		return nil, err
	}
	return raw, nil
}

// ConfirmIdle requires native activity evidence, independently of history.
// The controller must serialize this point-in-time check with new dispatch.
func (b *liveBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	if b.speed != nil && b.speed.Busy() {
		return false, nil
	}
	if err := b.check(ctx); err != nil {
		return false, err
	}
	if err := b.verify(ctx); err != nil {
		return false, err
	}
	ok, err := pirpc.ConfirmIdle(ctx, b.c)
	if err != nil || !ok {
		return false, safeBindingError(err)
	}
	if err := b.verify(ctx); err != nil {
		return false, err
	}
	if err := b.check(ctx); err != nil {
		return false, err
	}
	// A native idle report doesn't settle withdrawn approvals.
	b.dialogs.Lock()
	unresolved := len(b.dialogs.ambiguous) != 0
	b.dialogs.Unlock()
	return !unresolved && (b.speed == nil || !b.speed.Busy()), nil
}

// ReadLiveHistory authenticates (after, current native leaf] before sealing.
// The caller must serialize sealing with dispatch and establish quiescence. A
// successful probe authenticates a point in time, not a promise of future idle.
// Never substitute the last JSONL entry for an absent or unpersisted live leaf.
func (b *liveBinding) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	var zero driver.History
	if err := b.check(ctx); err != nil {
		return zero, err
	}
	q, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := b.verify(q); err != nil {
		return zero, err
	}
	h, err := b.d.readOwnedBranch(q, b.c, b.src.Key, after, b.emptyRoot)
	if err != nil {
		return zero, safeBindingError(err)
	}
	if err = b.verify(q); err != nil {
		return zero, err
	}
	return h, nil
}

// Never forward a provisional cursor. A brief read-only retry allows native
// persistence to catch up; exhaustion is absence of proof, not a replay grant.
func (b *binding) proveLeaves(ctx context.Context, requests <-chan string, results chan<- driver.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case turn := <-requests:
			q, cancel := context.WithTimeout(ctx, 3*time.Second)
			h, e := b.history(q, "")
			if e != nil && q.Err() == nil {
				select {
				case <-q.Done():
				case <-time.After(50 * time.Millisecond):
					h, e = b.history(q, "")
				}
			}
			cancel()
			if e == nil && h.Through != "" {
				select {
				case results <- driver.Event{Kind: driver.HistoryStable, TurnID: turn, ItemID: h.Through}:
				case <-ctx.Done():
					return
				}
			}
		}
	}
}

// ReadOwnedBranch uses the existing compatibility process. It does not
// open a second Pi. Both its active identity and branch must match storage.
func (d *Driver) ReadOwnedBranch(q context.Context, c *rpc.Client, k driver.NativeKey, cwd, after string) (driver.History, error) {
	_, rel, e := d.locator(k)
	if e != nil {
		return driver.History{}, e
	}
	guard := identityGuard{client: c, path: filepath.Join(d.root, rel), id: k.ID, cwd: cwd, disk: func() error {
		hdr, st, e := d.inspect(rel)
		if e != nil {
			return e
		}
		if !d.matches(k, rel, hdr.ID, st) || filepath.Clean(hdr.Cwd) != cwd {
			return driver.ErrHistory
		}
		return nil
	}}
	if e = guard.check(q); e != nil {
		return driver.History{}, e
	}
	h, e := d.readOwnedBranch(q, c, k, after, nil)
	if e != nil {
		return driver.History{}, e
	}
	if e = guard.check(q); e != nil {
		return driver.History{}, e
	}
	return h, nil
}
func (d *Driver) readOwnedBranch(q context.Context, c *rpc.Client, k driver.NativeKey, after string, empty func() (driver.History, error)) (driver.History, error) {
	var zero driver.History
	raw, err := pirpc.Entries(q, c)
	if err != nil {
		return zero, err
	}
	var tree struct {
		LeafID  string
		Entries []json.RawMessage
	}
	if json.Unmarshal(raw, &tree) != nil {
		return zero, driver.ErrHistory
	}
	if tree.LeafID == "" {
		// Absence is not evidence of an empty tree. Require an explicit null
		// leaf, an empty entries array, and an independently readable empty file.
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(raw, &fields)
		if after != "" || !bytes.Equal(bytes.TrimSpace(fields["leafId"]), []byte("null")) || tree.Entries == nil || len(tree.Entries) != 0 {
			return zero, driver.ErrHistory
		}
		if empty != nil {
			if h, e := empty(); e == nil {
				return h, nil
			}
		}
		h, e := d.ReadHistory(q, k, driver.Span{})
		if e != nil || h.Through != "" || len(h.Records) != 0 || h.Fingerprint == "" {
			return zero, driver.ErrHistory
		}
		return h, nil
	}
	chain, err := branchDigests(q, tree.LeafID, tree.Entries)
	if err != nil {
		return zero, err
	}
	return d.readHistory(q, k, driver.Span{After: after, Through: tree.LeafID}, chain)
}

func branchDigests(q context.Context, leaf string, records []json.RawMessage) (map[string][sha256.Size]byte, error) {
	type entry struct {
		raw    json.RawMessage
		parent string
	}
	entries := make(map[string]entry, len(records))
	for _, raw := range records {
		if err := q.Err(); err != nil {
			return nil, err
		}
		var e struct{ ID, ParentID string }
		if json.Unmarshal(raw, &e) != nil || e.ID == "" {
			return nil, driver.ErrHistory
		}
		if _, dup := entries[e.ID]; dup {
			return nil, driver.ErrHistory
		}
		entries[e.ID] = entry{raw, e.ParentID}
	}
	chain := map[string][sha256.Size]byte{}
	for id := leaf; id != ""; {
		if err := q.Err(); err != nil {
			return nil, err
		}
		e, ok := entries[id]
		if !ok {
			return nil, driver.ErrHistory
		}
		delete(entries, id) // cycles fail the same proof as a missing parent
		sum, err := entryDigest(e.raw)
		if err != nil {
			return nil, err
		}
		chain[id] = sum
		id = e.parent
	}
	return chain, nil
}

// RPC and JSONL need not serialize object members in the same order. Compare
// native records structurally without rounding JSON numbers to float64. The
// durable range fingerprint still uses the original persisted bytes.
func entryDigest(raw []byte) ([sha256.Size]byte, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value map[string]any
	if err := d.Decode(&value); err != nil {
		return [sha256.Size]byte{}, driver.ErrHistory
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return [sha256.Size]byte{}, driver.ErrHistory
	}
	return sha256.Sum256(canonical), nil
}
