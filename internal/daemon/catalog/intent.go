package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Intent is persisted before dispatching a native create. LogicalID may be
// empty for a new conversation. Reserved, when provided, is an exact identity,
// not a guess based on a displayed title or the newest file in the directory.
type Intent struct {
	OperationID, LogicalID, Instance, Kind, Namespace, CWD string
	Reserved                                               *driver.NativeKey
	// ReservedPath is a trusted, canonical path relative to a Pi namespace.
	// It fences publication but is not evidence of a file, inode or native ID.
	ReservedPath string `json:",omitempty"`
}

const pathTag = "pi-path:"

func validReservedPath(rel string) bool {
	return valid(rel, 8192) && filepath.IsLocal(rel) && filepath.Clean(rel) == rel && filepath.Ext(rel) == ".jsonl"
}

func keyPath(k driver.NativeKey) string {
	tag, rel, ok := strings.Cut(k.Discriminator, ":")
	if k.Kind == "pi" && ok && tag != "" && validReservedPath(rel) {
		return pathTag + rel
	}
	return ""
}

// A lease receipt pins a provisional file across renames. It is not a
// create response and never suffices to CommitCreate during recovery.
func leaseReceipt(k driver.NativeKey) string {
	if keyPath(k) == "" {
		return ""
	}
	tag, _, _ := strings.Cut(k.Discriminator, ":")
	return "pi-lease:" + tag
}

func (s *Store) RecordCreateLease(ctx context.Context, op, rel, tag string) error {
	if !validReservedPath(rel) || tag == "" || !valid(tag, 128) || strings.Contains(tag, ":") {
		return ErrConflict
	}
	return updateOne(s.db.ExecContext(ctx, `UPDATE operations SET native_receipt=? WHERE operation_id=? AND kind='create' AND stage='creating' AND native_receipt IN ('',?) AND EXISTS (SELECT 1 FROM create_intents i WHERE i.operation_id=? AND i.driver='pi' AND i.reserved_key=?)`, "pi-lease:"+tag, op, "pi-lease:"+tag, op, pathTag+rel))
}

type CreateDecision struct {
	Logical
	Dispatch     bool
	Stage        string
	ClientResult string
}

// BeginCreate grants Dispatch only to the transaction that first inserted the
// intent. A replay, including one after process death, must not call Open.
// BeginCreate is idempotent for identical parameters, even after a successful
// commit. A provisional logical record does not appear in discovery lists.
func (s *Store) BeginCreate(ctx context.Context, i Intent) (CreateDecision, error) {
	return s.beginCreate(ctx, i, nil)
}

// BeginClientCreate persists both the native reservation and a separate keyed
// digest of the immutable client request. Never infer this request from the
// current route or from a pre-v3 intent, even after the intent is bound.
func (s *Store) BeginClientCreate(ctx context.Context, i Intent, request []byte) (CreateDecision, error) {
	if len(request) == 0 {
		return CreateDecision{}, ErrConflict
	}
	return s.beginCreate(ctx, i, s.Digest(request))
}

func (s *Store) beginCreate(ctx context.Context, i Intent, clientDigest []byte) (v CreateDecision, err error) {
	if i.OperationID == "" || !valid(i.OperationID, 256) || !valid(i.LogicalID, 256) || i.Instance == "" || !valid(i.Instance, 256) || i.Kind == "" || !valid(i.Kind, 128) || i.Namespace == "" || !valid(i.Namespace, 8192) || canon(i.CWD) == "" {
		return v, errors.New("invalid native creation intent")
	}
	reserved := ""
	if i.Reserved != nil {
		if !validKey(*i.Reserved) || i.Reserved.Kind != i.Kind || i.Reserved.Namespace != i.Namespace {
			return v, ErrConflict
		}
		reserved = keyID(*i.Reserved)
	}
	if i.ReservedPath != "" {
		if reserved != "" || i.Kind != "pi" || !validReservedPath(i.ReservedPath) {
			return v, ErrConflict
		}
		reserved = pathTag + i.ReservedPath
	}
	raw, _ := json.Marshal(i)
	digest := s.Digest(raw)
	err = s.write(ctx, func(tx *sql.Tx) error {
		var prev []byte
		var id, stage, kind string
		e := tx.QueryRowContext(ctx, `SELECT logical_id,request_digest,stage,kind FROM operations WHERE operation_id=?`, i.OperationID).Scan(&id, &prev, &stage, &kind)
		if e == nil {
			if clientDigest != nil {
				return checkClientCreate(ctx, tx, i.OperationID, clientDigest, &v)
			}
			if kind != "create" || !bytes.Equal(prev, digest) || stage == "not_written" {
				return ErrConflict
			}
			v.Logical, e = get(ctx, tx, id)
			v.Stage = stage
			return e
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if i.Reserved != nil {
			_, e := owner(ctx, tx, reserved)
			if e == nil {
				return ErrOwnership
			}
			if !errors.Is(e, sql.ErrNoRows) {
				return e
			}
		}
		path := ""
		if i.ReservedPath != "" {
			path = i.ReservedPath
		} else if i.Reserved != nil {
			path = strings.TrimPrefix(keyPath(*i.Reserved), pathTag)
		}
		if path != "" {
			// Include exact-key reservations at the same location. A colon in
			// the relative path is data; only the first separator ends the inode.
			var occupied bool
			e = tx.QueryRowContext(ctx, `SELECT EXISTS(
				SELECT 1 FROM create_intents WHERE driver=? AND namespace=? AND
				CASE WHEN json_valid(reserved_key)
				  THEN substr(json_extract(reserved_key,'$[3]'),instr(json_extract(reserved_key,'$[3]'),':')+1)=?
				  ELSE reserved_key=? END
			) OR EXISTS(
				SELECT 1 FROM native_sessions WHERE driver=? AND namespace=? AND substr(discriminator,instr(discriminator,':')+1)=?
			)`, i.Kind, i.Namespace, path, pathTag+path, i.Kind, i.Namespace, path).Scan(&occupied)
			if e != nil {
				return e
			}
			if occupied {
				return ErrPending
			}
		}
		// Two uncorrelatable creations in the same native namespace/cwd must
		// not race each other. Exact keys can proceed independently.
		var pending bool
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM create_intents WHERE driver=? AND namespace=? AND (reserved_key=? AND ?<>'' OR cwd=? AND (reserved_key='' OR ?='')))`, i.Kind, i.Namespace, reserved, reserved, canon(i.CWD), reserved).Scan(&pending)
		if e != nil {
			return e
		}
		if pending {
			return ErrPending
		}
		id = i.LogicalID
		if id != "" {
			if err := noUnresolved(ctx, tx, id); err != nil {
				return err
			}
		}
		if id == "" {
			id, e = create(ctx, tx, i.CWD, "creating")
			if e != nil {
				return e
			}
		}
		v.Logical, e = get(ctx, tx, id)
		if e != nil {
			return e
		}
		if v.CWD != canon(i.CWD) {
			return ErrConflict
		}
		now := time.Now().UnixMilli()
		_, e = tx.ExecContext(ctx, `INSERT INTO operations(operation_id,kind,logical_id,request_digest,stage,created,updated) VALUES(?,'create',?,?,'creating',?,?)`, i.OperationID, id, digest, now, now)
		if e != nil {
			return e
		}
		if clientDigest != nil {
			if _, e = tx.ExecContext(ctx, `INSERT INTO client_creates(operation_id,client_digest) VALUES(?,?)`, i.OperationID, clientDigest); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO create_intents VALUES(?,?,?,?,?,?)`, i.OperationID, i.Instance, i.Kind, i.Namespace, canon(i.CWD), reserved)
		v.Dispatch, v.Stage = true, "creating"
		return e
	})
	if err != nil {
		return CreateDecision{}, err
	}
	return
}

// CommitCreate is called with identity evidence obtained from the actual
// create response, never with a discovery candidate. Ownership, the receipt
// and publication are committed atomically. An identical late reply is safe.
func (s *Store) CommitCreate(ctx context.Context, op, instance string, m driver.Metadata) (v Logical, err error) {
	if err = validate(instance, m); err != nil {
		return
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		var id, stage, key, receipt string
		e := tx.QueryRowContext(ctx, `SELECT logical_id,stage,coalesce(target_native,''),native_receipt FROM operations WHERE kind='create' AND operation_id=?`, op).Scan(&id, &stage, &key, &receipt)
		if e != nil {
			return e
		}
		if stage == "bound" {
			if key != keyID(m.Key) {
				return ErrConflict
			}
			v, e = get(ctx, tx, id)
			return e
		}
		var expect, kind, ns, cwd, r string
		e = tx.QueryRowContext(ctx, `SELECT instance,driver,namespace,cwd,reserved_key FROM create_intents WHERE operation_id=?`, op).Scan(&expect, &kind, &ns, &cwd, &r)
		if e != nil {
			return e
		}
		if expect != instance || kind != m.Key.Kind || ns != m.Key.Namespace || cwd != canon(m.CWD) || (r != "" && r != keyID(m.Key) && r != keyPath(m.Key)) {
			return ErrConflict
		}
		if strings.HasPrefix(r, pathTag) {
			if receipt == "" || receipt != leaseReceipt(m.Key) {
				return ErrConflict
			}
			// A different header, inode or locator was actually observed
			// during this reservation. Do not clear its quarantine just
			// because the expected file is now back at the expected path.
			var ambiguous bool
			e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM uncertain_candidates WHERE operation_id=? AND native_key<>?)`, op, keyID(m.Key)).Scan(&ambiguous)
			if e != nil {
				return e
			}
			if ambiguous {
				return ErrConflict
			}
		}
		if e = attach(ctx, tx, id, instance, m, "creation"); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE operations SET stage='bound',target_native=?,updated=? WHERE operation_id=?`, keyID(m.Key), time.Now().UnixMilli(), op); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM create_intents WHERE operation_id=?`, op); e != nil {
			return e
		}
		v, e = get(ctx, tx, id)
		return e
	})
	if err != nil {
		return Logical{}, err
	}
	return
}

// MarkCreateUnknown is a recovery action, not evidence of rejection. Call
// only once native creation is no longer in flight (including recovery after
// confirmed shutdown). Preserve ambiguous candidates and the intended cwd;
// unrelated directories need no longer wait on the whole namespace fence.
func (s *Store) MarkCreateUnknown(ctx context.Context, op string) error {
	return updateOne(s.db.ExecContext(ctx, `UPDATE operations SET stage='create_unknown',updated=? WHERE operation_id=? AND kind='create' AND stage IN ('creating','create_unknown')`, time.Now().UnixMilli(), op))
}

// EndUnsentCreate releases a fence only for an operation proven not to have
// created native state. A timeout is not such proof: leave the intent intact.
func (s *Store) EndUnsentCreate(ctx context.Context, op string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		r, e := tx.ExecContext(ctx, `DELETE FROM create_intents WHERE operation_id=?`, op)
		if err := updateOne(r, e); err != nil {
			return err
		}
		return updateOne(tx.ExecContext(ctx, `UPDATE operations SET stage='not_written',updated=? WHERE operation_id=? AND kind='create'`, time.Now().UnixMilli(), op))
	})
}

// DiscardEmptyCreate closes a path reservation after the owning actor proved
// it removed its own never-published empty shell. This is not 'not_written':
// the native process did run. A replay still may not dispatch.
func (s *Store) DiscardEmptyCreate(ctx context.Context, op string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		// Removing our own file cannot disambiguate another native key a
		// concurrent reader observed. Never cascade-delete such evidence.
		var seen bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM uncertain_candidates WHERE operation_id=?)`, op).Scan(&seen); err != nil {
			return err
		}
		if seen {
			return updateOne(tx.ExecContext(ctx, `UPDATE operations SET stage='create_unknown',updated=? WHERE operation_id=? AND kind='create' AND stage='creating'`, time.Now().UnixMilli(), op))
		}
		if err := updateOne(tx.ExecContext(ctx, `UPDATE operations SET stage='discarded_empty',updated=? WHERE operation_id=? AND kind='create' AND stage='creating'`, time.Now().UnixMilli(), op)); err != nil {
			return err
		}
		return updateOne(tx.ExecContext(ctx, `DELETE FROM create_intents WHERE operation_id=?`, op))
	})
}

// ReservedPathPending also works before there is a header from which a
// NativeKey could be authenticated. It can deny access, never authorize it.
func (s *Store) ReservedPathPending(ctx context.Context, ns, rel string) (bool, error) {
	if !validReservedPath(rel) {
		return false, ErrConflict
	}
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM create_intents WHERE driver='pi' AND namespace=? AND reserved_key=?)`, ns, pathTag+rel).Scan(&pending)
	return pending, err
}

// CreatePending checks the same durable fence used by discovery. A missing
// owner row alone isn't sufficient to authorize direct access by file.
func (s *Store) CreatePending(ctx context.Context, m driver.Metadata) (bool, error) {
	return blocked(ctx, s.db, m)
}

func (s *Store) PendingCreates(ctx context.Context) ([]Intent, error) {
	rows, e := s.db.QueryContext(ctx, `SELECT i.operation_id,o.logical_id,i.instance,i.driver,i.namespace,i.cwd,i.reserved_key FROM create_intents i JOIN operations o USING(operation_id) ORDER BY i.operation_id`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Intent{}
	for rows.Next() {
		var i Intent
		var reserved string
		if e := rows.Scan(&i.OperationID, &i.LogicalID, &i.Instance, &i.Kind, &i.Namespace, &i.CWD, &reserved); e != nil {
			return nil, e
		}
		if rel, ok := strings.CutPrefix(reserved, pathTag); ok {
			if i.Kind != "pi" || !validReservedPath(rel) {
				return nil, ErrConflict
			}
			i.ReservedPath = rel
		} else if reserved != "" {
			var a [4]string
			if e := json.Unmarshal([]byte(reserved), &a); e != nil {
				return nil, e
			}
			k := driver.NativeKey{Kind: a[0], Namespace: a[1], ID: a[2], Discriminator: a[3]}
			if !validKey(k) {
				return nil, ErrConflict
			}
			i.Reserved = &k
		}
		out = append(out, i)
	}
	return out, rows.Err()
}
