package catalog

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// A local store can authenticate its storage directory independently of an
// individual file. Keep that identity across daemon restarts in the optional
// incremental position, never an adapter's transient pagination token. Lost
// mounts or replaced directories invalidate the pass, not every session.
func (s *Store) beginRootScan(ctx context.Context, instance, ns, rootID string) (ScanToken, error) {
	t := ScanToken{Instance: instance, Namespace: ns}
	if !valid(instance, 256) || instance == "" || !valid(ns, 8192) || ns == "" || !valid(rootID, 256) {
		return t, errors.New("invalid discovery root")
	}
	var state string
	err := s.db.QueryRowContext(ctx, `INSERT INTO discovery_state(instance,namespace,generation,complete,availability,incremental_position) VALUES(?,?,1,0,'scanning',?) ON CONFLICT(instance,namespace) DO UPDATE SET generation=generation+1,complete=0,availability=CASE WHEN incremental_position='' OR incremental_position=excluded.incremental_position THEN 'scanning' ELSE 'storage_changed' END, incremental_position=CASE WHEN incremental_position='' THEN excluded.incremental_position ELSE incremental_position END RETURNING generation,availability`, instance, ns, rootID).Scan(&t.Generation, &state)
	if err == nil && state != "scanning" {
		err = driver.ErrHistory
	}
	return t, err
}

func (s *Store) scanNamespaces(ctx context.Context, instance string) ([]string, error) {
	rows, e := s.db.QueryContext(ctx, `SELECT namespace FROM discovery_state WHERE instance=? UNION SELECT namespace FROM native_sessions WHERE instance=?`, instance, instance)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var ns []string
	for rows.Next() {
		var n string
		if e = rows.Scan(&n); e != nil {
			return nil, e
		}
		ns = append(ns, n)
	}
	return ns, rows.Err()
}

// Close the result set before making any native call. NoteMissing rechecks
// this generation and ownership in its own transaction. No absence inferred
// from pagination, a missing root, or a timeout can delete an index entry.
func (s *Store) checkAbsent(ctx context.Context, t ScanToken, p metadataProbe, changed func()) error {
	type candidate struct {
		id string
		k  driver.NativeKey
	}
	after := ""
	var first error
	for {
		// An empty native thread may never enter the backend's list. Do not
		// probe omitted members of hidden sessions on every background pass.
		// Restoring a session triggers a refresh and re-enables these checks.
		rows, e := s.db.QueryContext(ctx, `SELECT n.native_key,n.driver,n.native_id,n.discriminator
			FROM native_sessions n JOIN logical_sessions l ON l.logical_id=n.logical_id
			WHERE l.hidden=0 AND n.instance=? AND n.namespace=? AND n.discovery_batch<?
			AND n.availability NOT IN ('missing','storage_changed','deleted') AND n.native_key>?
			ORDER BY n.native_key LIMIT 128`, t.Instance, t.Namespace, t.Generation, after)
		if e != nil {
			return e
		}
		var batch []candidate
		for rows.Next() {
			v := candidate{}
			v.k.Namespace = t.Namespace
			if e = rows.Scan(&v.id, &v.k.Kind, &v.k.ID, &v.k.Discriminator); e != nil {
				rows.Close()
				return e
			}
			batch = append(batch, v)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if len(batch) == 0 {
			return first
		}
		for _, v := range batch {
			if e = ctx.Err(); e != nil {
				return e
			}
			probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			e = p.ProbeMetadata(probeCtx, v.k)
			if deadline := probeCtx.Err(); deadline != nil {
				e = deadline
			}
			replaced := false
			if v.k.Kind == "pi" && errors.Is(e, driver.ErrHistory) && probeCtx.Err() == nil {
				// ErrHistory alone can mean a temporary read or root failure.
				// Require a different inode observed at this exact locator in
				// this pass, then positively authenticate the candidate again.
				tag, rel, ok := strings.Cut(v.k.Discriminator, ":")
				if ok && tag != "" && rel != "" {
					other := driver.NativeKey{Kind: "pi", Namespace: t.Namespace}
					x := s.db.QueryRowContext(probeCtx, `SELECT native_id,discriminator FROM native_sessions WHERE instance=? AND namespace=? AND driver='pi' AND discovery_batch=? AND substr(discriminator,instr(discriminator,':')+1)=? AND substr(discriminator,1,instr(discriminator,':')-1)<>? LIMIT 1`, t.Instance, t.Namespace, t.Generation, rel, tag).Scan(&other.ID, &other.Discriminator)
					if x == nil {
						replaced = p.ProbeMetadata(probeCtx, other) == nil && probeCtx.Err() == nil
					} else if !errors.Is(x, sql.ErrNoRows) {
						e = x
					}
				}
			}
			cancel()
			if replaced {
				var ch bool
				ch, e = s.noteUnavailable(ctx, t, v.k, "storage_changed")
				if ch {
					changed()
				}
			} else if errors.Is(e, driver.ErrNotFound) {
				var ch bool
				ch, e = s.NoteMissing(ctx, t, v.k, e)
				if ch {
					changed()
				}
			}
			if first == nil {
				first = e
			}
		}
		after = batch[len(batch)-1].id
	}
}
