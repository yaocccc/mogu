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

func (s *Store) BeginScan(ctx context.Context, instance, namespace string) (ScanToken, error) {
	out := ScanToken{Instance: instance, Namespace: namespace}
	if instance == "" || !valid(instance, 256) || namespace == "" || !valid(namespace, 8192) {
		return out, errors.New("invalid scan namespace")
	}
	e := s.db.QueryRowContext(ctx, `INSERT INTO discovery_state(instance,namespace,generation,complete,availability) VALUES(?,?,1,0,'scanning') ON CONFLICT(instance,namespace) DO UPDATE SET generation=generation+1,complete=0,availability='scanning',incremental_position='' RETURNING generation`, instance, namespace).Scan(&out.Generation)
	return out, e
}
func (s *Store) ObserveScan(ctx context.Context, t ScanToken, m driver.Metadata) (Logical, bool, error) {
	if m.Key.Namespace != t.Namespace || t.Generation <= 0 {
		return Logical{}, false, ErrStaleScan
	}
	return s.observe(ctx, t.Instance, m, &t)
}

// A partial/failed scan is evidence about the enumeration, not about a
// specific native session. Finishing even a reliable scan alone marks none
// missing. The caller must perform a targeted read-only existence probe.
func (s *Store) FinishScan(ctx context.Context, t ScanToken, complete bool) error {
	status := "incomplete"
	if complete {
		status = "available"
	}
	r, e := s.db.ExecContext(ctx, `UPDATE discovery_state SET complete=?,availability=? WHERE instance=? AND namespace=? AND generation=? AND availability='scanning'`, complete, status, t.Instance, t.Namespace, t.Generation)
	if e = updateOne(r, e); errors.Is(e, sql.ErrNoRows) {
		return ErrStaleScan
	}
	return e
}
func (s *Store) NoteMissing(ctx context.Context, t ScanToken, k driver.NativeKey, probeErr error) (bool, error) {
	if !errors.Is(probeErr, driver.ErrNotFound) || k.Namespace != t.Namespace {
		return false, errors.New("targeted not-found evidence required")
	}
	return s.noteUnavailable(ctx, t, k, "missing")
}

func (s *Store) noteUnavailable(ctx context.Context, t ScanToken, k driver.NativeKey, state string) (bool, error) {
	var changed bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		var ok bool
		e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM discovery_state WHERE instance=? AND namespace=? AND generation=? AND complete=1)`, t.Instance, t.Namespace, t.Generation).Scan(&ok)
		if e != nil {
			return e
		}
		if !ok {
			return ErrStaleScan
		}
		r, e := tx.ExecContext(ctx, `UPDATE native_sessions SET availability=? WHERE native_key=? AND instance=? AND discovery_batch<? AND availability<>'deleted' AND availability<>?`, state, keyID(k), t.Instance, t.Generation, state)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		changed = n == 1
		return e
	})
	return changed, err
}
