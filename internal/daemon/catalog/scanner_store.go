package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (s *Store) beginRootScan(ctx context.Context, i driver.Instance, ns, rootID string) (ScanToken, error) {
	return s.beginScan(ctx, i, ns, &rootID)
}

// rootKeys names the meta rows pinning one discovery root. The second row
// exists only while the current fingerprint differs from the pinned one.
func rootKeys(instance, ns string) (root, changed string) {
	r, _ := json.Marshal([3]string{"root", instance, ns})
	c, _ := json.Marshal([3]string{"root_changed", instance, ns})
	return string(r), string(c)
}

// rootPinned requires the caller's root to still be pinned and unchanged.
const rootPinned = `EXISTS(SELECT 1 FROM meta WHERE key=? AND value=?) AND NOT EXISTS(SELECT 1 FROM meta WHERE key=?)`

// The root pin survives restarts. A missing mount or replaced directory
// invalidates the pass, not every session. Write only on a real transition.
func (s *Store) pinRoot(ctx context.Context, instance, ns, rootID string) error {
	if !valid(rootID, 256) {
		return errors.New("invalid discovery root")
	}
	rootKey, changedKey := rootKeys(instance, ns)
	var pinned string
	var changed bool
	err := s.db.QueryRowContext(ctx, `SELECT value,EXISTS(SELECT 1 FROM meta WHERE key=?) FROM meta WHERE key=?`, changedKey, rootKey).Scan(&pinned, &changed)
	if errors.Is(err, sql.ErrNoRows) {
		if rootID == "" {
			return nil
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO meta VALUES(?,?)`, rootKey, rootID)
		return err
	}
	if err != nil {
		return err
	}
	mismatch := pinned != rootID
	if mismatch != changed {
		if mismatch {
			_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO meta VALUES(?,1)`, changedKey)
		} else {
			_, err = s.db.ExecContext(ctx, `DELETE FROM meta WHERE key=?`, changedKey)
		}
		if err != nil {
			return err
		}
	}
	if mismatch {
		return driver.ErrHistory
	}
	return nil
}

// Take the difference only after a complete walk. A missing entry is only
// a candidate: a fresh targeted probe must still authenticate its absence.
func (s *Store) checkAbsent(ctx context.Context, t ScanToken, p metadataProbe, changed func()) error {
	s.scanMu.Lock()
	pass := s.pass(t, true)
	if pass == nil {
		s.scanMu.Unlock()
		return ErrStaleScan
	}
	var absent []driver.NativeKey
	for k, v := range pass.rows {
		if v.candidate(t) {
			absent = append(absent, k)
		}
	}
	s.scanMu.Unlock()
	var first error
	for _, k := range absent {
		if err := ctx.Err(); err != nil {
			return err
		}
		probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		e := p.ProbeMetadata(probeCtx, k)
		if deadline := probeCtx.Err(); deadline != nil {
			e = deadline
		}
		if errors.Is(e, errProbeRoot) {
			cancel()
			return e
		}
		var replacement *driver.NativeKey
		if errors.Is(e, driver.ErrHistory) && probeCtx.Err() == nil {
			// ErrHistory alone can mean a temporary read or root failure.
			// Require a different object seen at this exact locator in this
			// pass, then positively authenticate that replacement again.
			if other, ok := s.replacement(t, k); ok && p.ProbeMetadata(probeCtx, other) == nil && probeCtx.Err() == nil {
				replacement = &other
			}
		}
		cancel()
		var ch bool
		if replacement != nil {
			ch, e = s.noteUnavailable(ctx, t, k, replacement)
		} else if errors.Is(e, driver.ErrNotFound) {
			ch, e = s.NoteMissing(ctx, t, k, e)
		}
		if ch {
			changed()
		}
		first = cmp.Or(first, e)
	}
	return first
}

func (s *Store) replacement(t ScanToken, old driver.NativeKey) (driver.NativeKey, bool) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	codec := s.format.Policy(old.Kind).Locator
	rel, object, ok := locate(codec, old)
	p := s.pass(t, true)
	if !ok || p == nil || !p.rows[old].candidate(t) || old.Namespace != t.Namespace {
		return driver.NativeKey{}, false
	}
	for k, v := range p.rows {
		if k.Kind != old.Kind || k.Namespace != old.Namespace || v.owner != t.Instance || !v.seen || v.availability != "available" {
			continue
		}
		path, other, ok := locate(codec, k)
		if ok && path == rel && other != object {
			return k, true
		}
	}
	return driver.NativeKey{}, false
}
