package catalog

import (
	"context"
	"database/sql"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// ScanToken is for a single enumeration, not a persistent native page token.
// An old scan cannot change availability or publish its next page after a
// newer scan has begun. No sqlite transaction spans native I/O.
type ScanToken struct {
	Instance, Namespace string
	Generation          int64
}

var ErrStaleScan = errors.New("stale discovery scan")

type scanScope struct{ instance, namespace string }

type scanPass struct {
	rootID                string
	generation, published int64
	lastCount             int
	rows                  map[driver.NativeKey]*scanEntry
}

type scanEntry struct {
	logical             Logical
	owner, availability string
	alias, seen         bool
}

func (s *Store) BeginScan(ctx context.Context, instance, namespace string) (ScanToken, error) {
	return s.beginScan(ctx, driver.Instance{ID: instance}, namespace, nil)
}

// Snapshot membership before walking the backend. Sessions created later
// aren't candidates for absence. Only the two counters outlive the pass.
func (s *Store) beginScan(ctx context.Context, backend driver.Instance, ns string, rootID *string) (ScanToken, error) {
	instance := backend.ID
	t := ScanToken{Instance: instance, Namespace: ns}
	if instance == "" || !valid(instance, 256) || ns == "" || !valid(ns, 8192) {
		return t, errors.New("invalid scan namespace")
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.scans == nil {
		s.scans = make(map[scanScope]*scanPass)
	}
	scope := scanScope{instance, ns}
	p := s.scans[scope]
	if p == nil {
		p = &scanPass{}
		s.scans[scope] = p
	}
	p.generation++
	p.rows = nil
	p.rootID = ""
	t.Generation = p.generation
	if rootID != nil {
		p.rootID = *rootID
		if err := s.pinRoot(ctx, instance, ns, *rootID); err != nil {
			return t, err
		}
	}
	const membership = `n.native_id,NULLIF(n.discriminator,''),n.instance,n.availability,m.instance IS NOT NULL,` + logicalFields + `
		FROM native_sessions n JOIN logical_sessions l USING(logical_id)
		LEFT JOIN member_instances m ON m.native_key=n.native_key AND m.instance=?
		WHERE n.namespace=? AND (n.instance=? OR m.instance IS NOT NULL)`
	query := "SELECT n.driver," + membership
	args := []any{instance, ns, instance}
	var v scanEntry
	var disc sql.NullString
	var lbuf logicalScanBuf
	k := driver.NativeKey{Namespace: ns, Kind: backend.Kind}
	dest := append([]any{&k.Kind, &k.ID, &disc, &v.owner, &v.availability, &v.alias}, lbuf.dest()...)
	if backend.Kind != "" {
		// Root scans know the leading columns of the identity index.
		// A previous driver cannot be probed by this one.
		query = "SELECT " + membership + " AND n.driver=?"
		args = append(args, backend.Kind)
		dest = dest[1:]
	}
	rows, err := s.rd.QueryContext(ctx, query, args...)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	snapshot := make(map[driver.NativeKey]*scanEntry, p.lastCount)
	var slab []scanEntry
	if p.lastCount > 0 {
		slab = make([]scanEntry, p.lastCount)
	}
	used := 0
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return t, err
		}
		k.Discriminator = disc.String
		v.logical = lbuf.finish()
		if used == len(slab) {
			slab = make([]scanEntry, 64)
			used = 0
		}
		slab[used] = v
		snapshot[k] = &slab[used]
		used++
	}
	if err := rows.Err(); err != nil {
		return t, err
	}
	p.lastCount = len(snapshot)
	p.rows = snapshot
	return t, nil
}

// Caller holds scanMu. Completion publishes a generation to invalidate
// in-memory timeline hints, not to certify absence.
func (s *Store) pass(t ScanToken, complete bool) *scanPass {
	p := s.scans[scanScope{t.Instance, t.Namespace}]
	if p == nil || p.rows == nil || p.generation != t.Generation || (p.published == t.Generation) != complete {
		return nil
	}
	return p
}

func (s *Store) ObserveScan(ctx context.Context, t ScanToken, m driver.Metadata) (Logical, bool, error) {
	if m.Key.Namespace != t.Namespace || t.Generation <= 0 {
		return Logical{}, false, ErrStaleScan
	}
	return s.observe(ctx, t.Instance, m, &t)
}

type scanObservation struct {
	meta     driver.Metadata
	activity int64
	parent   *driver.NativeKey
}

type parentLink struct {
	child, parent driver.NativeKey
}

// observeScanBatch folds unchanged scan rows under one scanMu acquisition and
// groups new rows, availability transitions, and activity updates into a single
// SQLite write transaction.
func (s *Store) observeScanBatch(ctx context.Context, t ScanToken, items []scanObservation) (bool, []parentLink, error) {
	if len(items) == 0 {
		return false, nil, nil
	}
	if t.Generation <= 0 {
		return false, nil, ErrStaleScan
	}
	for i := range items {
		m := items[i].meta
		if m.Key.Namespace != t.Namespace {
			return false, nil, ErrStaleScan
		}
		if err := validate(t.Instance, m); err != nil {
			return false, nil, err
		}
		if items[i].activity < 0 {
			return false, nil, errors.New("invalid native activity timestamp")
		}
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, nil, err
	}
	p := s.pass(t, false)
	if p == nil {
		return false, nil, ErrStaleScan
	}
	type actUpdate struct {
		logicalID string
		key       driver.NativeKey
		at        int64
	}
	var writeIdxs []int
	var actUpdates []actUpdate
	var parents []parentLink
	var otherScans []*scanPass
	for scope, other := range s.scans {
		if other != p && scope.namespace == t.Namespace && other.rows != nil {
			otherScans = append(otherScans, other)
		}
	}
	markUnchanged := func(k driver.NativeKey, row *scanEntry) {
		row.seen = true
		for _, other := range otherScans {
			if ov := other.rows[k]; ov != nil {
				ov.seen = true
				if ov.availability != "deleted" {
					ov.availability = row.availability
				}
				ov.logical = row.logical
			}
		}
	}
	for i := range items {
		it := &items[i]
		m := it.meta
		if row := p.rows[m.Key]; row != nil && row.alias && (row.availability == "deleted" || row.availability == observedAvailability(row.logical, m)) {
			markUnchanged(m.Key, row)
			if it.activity > row.logical.Activity {
				actUpdates = append(actUpdates, actUpdate{logicalID: row.logical.ID, key: m.Key, at: it.activity})
			}
			if it.parent != nil && (p.rows[*it.parent] == nil || p.rows[*it.parent].logical.ID != row.logical.ParentID) {
				parents = append(parents, parentLink{child: m.Key, parent: *it.parent})
			}
			continue
		}
		writeIdxs = append(writeIdxs, i)
	}
	if len(writeIdxs) == 0 && len(actUpdates) == 0 {
		return false, parents, nil
	}
	type writtenRow struct {
		idx     int
		logical Logical
		created bool
	}
	written := make([]writtenRow, 0, len(writeIdxs))
	var changed bool
	err := s.write(ctx, func(tx *writeTx) error {
		for _, idx := range writeIdxs {
			it := &items[idx]
			v, ch, created := tx.observeOne(ctx, t.Instance, it.meta)
			if tx.err != nil {
				return tx.err
			}
			changed = changed || ch
			if v.ID != "" && it.activity > v.Activity {
				if n := tx.affected(`UPDATE logical_sessions SET activity=? WHERE logical_id=? AND activity<?`, it.activity, v.ID, it.activity); n != 0 {
					v.Activity = it.activity
					changed = true
				}
			}
			written = append(written, writtenRow{idx: idx, logical: v, created: created})
		}
		for _, u := range actUpdates {
			if n := tx.affected(`UPDATE logical_sessions SET activity=? WHERE logical_id=? AND activity<?`, u.at, u.logicalID, u.at); n != 0 {
				changed = true
			}
		}
		return tx.err
	})
	if err != nil {
		return false, nil, err
	}
	for _, w := range written {
		it := &items[w.idx]
		if w.logical.ID == "" {
			continue
		}
		s.markSeen(t.Instance, it.meta.Key, w.logical, observedAvailability(w.logical, it.meta), w.created)
		if it.parent != nil && (p.rows[*it.parent] == nil || p.rows[*it.parent].logical.ID != w.logical.ParentID) {
			parents = append(parents, parentLink{child: it.meta.Key, parent: *it.parent})
		}
	}
	for _, u := range actUpdates {
		if row := p.rows[u.key]; row != nil && u.at > row.logical.Activity {
			row.logical.Activity = u.at
		}
		for _, other := range otherScans {
			if ov := other.rows[u.key]; ov != nil && u.at > ov.logical.Activity {
				ov.logical.Activity = u.at
			}
		}
	}
	return changed, parents, nil
}

// A positive observation from any alias, including a direct open during
// a targeted probe, supersedes negative evidence for this native identity.
func (s *Store) markSeen(instance string, k driver.NativeKey, l Logical, availability string, created bool) {
	for scope, p := range s.scans {
		if scope.namespace != k.Namespace || p.rows == nil {
			continue
		}
		v := p.rows[k]
		if v == nil {
			if !created || scope.instance != instance {
				continue
			}
			// A newly observed member can help prove a replacement.
			v = &scanEntry{owner: instance}
			p.rows[k] = v
		}
		v.seen = true
		if v.availability != "deleted" {
			v.availability = availability
		}
		v.logical = l
		v.alias = v.alias || scope.instance == instance
	}
}

func (s *Store) FinishScan(ctx context.Context, t ScanToken, complete bool) error {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	p := s.pass(t, false)
	if p == nil {
		return ErrStaleScan
	}
	if complete && ctx.Err() == nil {
		p.published = t.Generation
	} else {
		p.rows = nil
	}
	return ctx.Err()
}

func (s *Store) releaseScan(t ScanToken) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if p := s.pass(t, true); p != nil {
		p.rows = nil
	}
}

func (s *Store) NoteMissing(ctx context.Context, t ScanToken, k driver.NativeKey, probeErr error) (bool, error) {
	if !errors.Is(probeErr, driver.ErrNotFound) || errors.Is(probeErr, errProbeRoot) || k.Namespace != t.Namespace {
		return false, errors.New("targeted not-found evidence required")
	}
	return s.noteUnavailable(ctx, t, k, nil)
}

func (v *scanEntry) candidate(t ScanToken) bool {
	return v != nil && !v.seen && v.owner == t.Instance && !v.logical.Hidden &&
		v.availability != "missing" && v.availability != "storage_changed" && v.availability != "deleted"
}

func (s *Store) noteUnavailable(ctx context.Context, t ScanToken, k driver.NativeKey, replacement *driver.NativeKey) (bool, error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	p := s.pass(t, true)
	if p == nil {
		return false, ErrStaleScan
	}
	v := p.rows[k]
	if !v.candidate(t) {
		return false, nil
	}
	// Revalidate ownership, visibility and the previous status at publication.
	state := "missing"
	query := `UPDATE native_sessions SET availability=?
		WHERE native_key=? AND instance=? AND logical_id=? AND availability=?
		AND EXISTS(SELECT 1 FROM logical_sessions l WHERE l.logical_id=native_sessions.logical_id AND l.hidden=0)`
	args := []any{state, keyID(k), t.Instance, v.logical.ID, v.availability}
	if replacement != nil {
		if p.rootID == "" {
			return false, driver.ErrHistory
		}
		state = "storage_changed"
		args[0] = state
		query += ` AND EXISTS(SELECT 1 FROM native_sessions WHERE native_key=? AND instance=? AND availability='available')`
		args = append(args, keyID(*replacement), t.Instance)
	}
	// Another writer may have invalidated the root while we probed.
	if p.rootID != "" {
		query += ` AND EXISTS(SELECT 1 FROM discovery_roots WHERE instance=? AND namespace=? AND root_id=? AND storage_changed=0)`
		args = append(args, t.Instance, t.Namespace, p.rootID)
	}
	n, err := affected(s.db.ExecContext(ctx, query, args...))
	if n > 0 {
		for _, active := range s.scans {
			if row := active.rows[k]; row != nil {
				row.availability = state
			}
		}
	}
	return n > 0, err
}
