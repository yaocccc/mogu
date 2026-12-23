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

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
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

func validOptionalCWD(raw, expected string) bool {
	return raw == "" || filepath.IsAbs(raw) && filepath.Clean(raw) == expected
}

func decodeStateIdentity(raw json.RawMessage, expectedPath, expectedID, expectedCWD string) (string, bool) {
	var st struct {
		SessionFile, SessionID, Cwd draftField[string]
	}
	if json.Unmarshal(raw, &st) != nil || st.SessionFile.value != expectedPath || st.SessionID.value == "" ||
		expectedID != "" && st.SessionID.value != expectedID || !validOptionalCWD(st.Cwd.value, expectedCWD) {
		return "", false
	}
	return st.SessionID.value, true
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
	if _, ok := decodeStateIdentity(raw, g.path, g.id, g.cwd); !ok {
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

// HistorySelection pins a lower bound for edits of a watched history.
// While a writer is present only use its authenticated observations.
func (d *Driver) HistorySelection(k driver.NativeKey) os.FileInfo {
	if v, ok := d.active.Load(k); ok {
		st, _ := v.(*binding).guard.selected.Load().(os.FileInfo)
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

// Only the reserved, still-active writer may attest an unpersisted empty root.
func (b *binding) emptyRoot() (driver.History, error) {
	if !b.reserved {
		return driver.History{}, driver.ErrHistory
	}
	st, e := os.Lstat(b.guard.path)
	if e != nil || st.Size() != 0 {
		return driver.History{}, driver.ErrHistory
	}
	return driver.History{Fingerprint: session.RootFingerprint(session.Header{ID: b.src.Key.ID, Cwd: b.cwd}), CWD: b.cwd}, nil
}

// Native state must explicitly report all three activity facts. The field
// decoder also rejects repeated keys, even if the last value says idle.
type activityFields struct {
	IsStreaming, IsCompacting draftField[*bool]
	PendingMessageCount       draftField[*int]
}

func (a activityFields) valid() bool {
	return a.IsStreaming.value != nil && a.IsCompacting.value != nil &&
		a.PendingMessageCount.value != nil && *a.PendingMessageCount.value >= 0
}

func (a activityFields) idle() bool {
	return !*a.IsStreaming.value && !*a.IsCompacting.value && *a.PendingMessageCount.value == 0
}

func nativeIdle(raw json.RawMessage) (bool, error) {
	var st activityFields
	if json.Unmarshal(raw, &st) != nil || !st.valid() {
		return false, errors.New("native idle state unconfirmed")
	}
	return st.idle(), nil
}

// ConfirmIdle brackets the authenticated native state with the event pump so
// a stale reply cannot certify idle over a run or compaction transition.
// The controller still serializes this point-in-time check with dispatch.
func (b *binding) ConfirmIdle(ctx context.Context) (bool, error) {
	if err := b.check(ctx); err != nil {
		return false, err
	}
	if err := b.verify(ctx); err != nil {
		return false, err
	}
	before, err := b.activityStamp(ctx)
	if errors.Is(err, driver.ErrBusy) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	raw, err := b.guard.state(ctx)
	if err != nil {
		return false, err
	}
	ok, err := nativeIdle(raw)
	if err != nil || !ok {
		return false, safeBindingError(err)
	}
	after, err := b.activityStamp(ctx)
	if errors.Is(err, driver.ErrBusy) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := b.check(ctx); err != nil {
		return false, err
	}
	// A native idle report doesn't settle outstanding or withdrawn approvals.
	b.dialogs.Lock()
	unresolved := len(b.dialogs.pending) != 0 || len(b.dialogs.ambiguous) != 0
	b.dialogs.Unlock()
	return before == after && !unresolved, nil
}

// ReadLiveHistory authenticates (after, current native leaf] before sealing.
// The caller must serialize sealing with dispatch and establish quiescence. A
// successful probe authenticates a point in time, not a promise of future idle.
// Never substitute the last JSONL entry for an absent or unpersisted live leaf.
func (b *binding) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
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

// Compaction can replace the selected leaf without changing the display turn.
// Carry both fences across the read; only the pump can publish the result.
type leafProbe struct {
	turn       string
	compaction uint64
	through    string
}

// Never forward a provisional cursor. A brief read-only retry allows native
// persistence to catch up; exhaustion is absence of proof, not a replay grant.
func (b *binding) proveLeaves(ctx context.Context, requests <-chan leafProbe, results chan<- leafProbe) {
	for {
		select {
		case <-ctx.Done():
			return
		case probe := <-requests:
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
				probe.through = h.Through
				select {
				case results <- probe:
				case <-ctx.Done():
					return
				}
			}
		}
	}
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
	sum, err := fsutil.CanonicalJSONDigest(raw, true)
	if err != nil {
		return [sha256.Size]byte{}, driver.ErrHistory
	}
	return sum, nil
}
