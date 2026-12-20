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

// Intent is persisted before dispatching a native create. LogicalID is
// assigned by the store and returned in PendingCreates. Reserved, when provided, is an exact identity,
// not a guess based on a displayed title or the newest file in the directory.
type Intent struct {
	OperationID, LogicalID, Instance, Kind, Namespace, CWD string
	Reserved                                               *driver.NativeKey
	// ReservedPath is a trusted, canonical path relative to a Pi namespace.
	// It fences publication but is not evidence of a file, inode or native ID.
	ReservedPath string `json:",omitempty"`
	// Received is private recovery evidence from PendingCreates, not a reservation.
	Received *driver.NativeKey `json:"-"`
}

const pathTag = "pi-path:"

func validReservedPath(rel string) bool {
	return valid(rel, 8192) && filepath.IsLocal(rel) && filepath.Clean(rel) == rel && filepath.Ext(rel) == ".jsonl"
}

// An inode receipt pins a provisional file across renames. It is not a
// create response and never suffices to CommitCreate during recovery.
func piReservation(k driver.NativeKey) (path, receipt string) {
	tag, rel, ok := strings.Cut(k.Discriminator, ":")
	if k.Kind == "pi" && ok && tag != "" && validReservedPath(rel) {
		return pathTag + rel, "pi-lease:" + tag
	}
	return "", ""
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
// current route or a native reservation, even after the intent is bound.
func (s *Store) BeginClientCreate(ctx context.Context, i Intent, request []byte) (CreateDecision, error) {
	if len(request) == 0 {
		return CreateDecision{}, ErrConflict
	}
	return s.beginCreate(ctx, i, s.Digest(request))
}

func (s *Store) beginCreate(ctx context.Context, i Intent, clientDigest []byte) (v CreateDecision, err error) {
	cwd := canon(i.CWD)
	if i.OperationID == "" || !valid(i.OperationID, 256) || i.LogicalID != "" || i.Instance == "" || !valid(i.Instance, 256) || i.Kind == "" || !valid(i.Kind, 128) || i.Namespace == "" || !valid(i.Namespace, 8192) || cwd == "" {
		return v, errors.New("invalid native creation intent")
	}
	if i.Received != nil {
		return v, ErrConflict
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
	err = s.write(ctx, func(tx *writeTx) error {
		var prev []byte
		var id, stage, kind string
		e := tx.raw.QueryRowContext(ctx, `SELECT logical_id,request_digest,stage,kind FROM operations WHERE operation_id=?`, i.OperationID).Scan(&id, &prev, &stage, &kind)
		if e == nil {
			if clientDigest != nil {
				return checkClientCreate(ctx, tx.raw, i.OperationID, clientDigest, &v)
			}
			if kind != "create" || !bytes.Equal(prev, digest) || stage == "not_written" {
				return ErrConflict
			}
			v.Logical, v.Stage = tx.logical(id), stage
			return tx.err
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		path := i.ReservedPath
		if i.Reserved != nil {
			if _, found := tx.findOwner(reserved); found {
				return ErrOwnership
			}
			tagged, _ := piReservation(*i.Reserved)
			path = strings.TrimPrefix(tagged, pathTag)
		}
		if path != "" {
			// Include exact-key reservations at the same location. A colon in
			// the relative path is data; only the first separator ends the inode.
			tx.require(false, ErrPending, `SELECT EXISTS(
				SELECT 1 FROM create_intents WHERE driver=? AND namespace=? AND
				CASE WHEN json_valid(reserved_key)
				  THEN substr(json_extract(reserved_key,'$[3]'),instr(json_extract(reserved_key,'$[3]'),':')+1)=?
				  ELSE reserved_key=? END
			) OR EXISTS(
				SELECT 1 FROM native_sessions WHERE driver=? AND namespace=? AND substr(discriminator,instr(discriminator,':')+1)=?
			)`, i.Kind, i.Namespace, path, pathTag+path, i.Kind, i.Namespace, path)
		}
		// Two uncorrelatable creations in the same native namespace/cwd must
		// not race each other. Exact keys can proceed independently.
		tx.require(false, ErrPending, `SELECT EXISTS(SELECT 1 FROM create_intents WHERE driver=? AND namespace=? AND (reserved_key=? AND ?<>'' OR cwd=? AND (reserved_key='' OR ?='')))`, i.Kind, i.Namespace, reserved, reserved, cwd, reserved)
		id = tx.create(i.CWD, "creating")
		v.Logical = tx.logical(id)
		if v.CWD != cwd {
			return ErrConflict
		}
		now := time.Now().UnixMilli()
		tx.exec(`INSERT INTO operations(operation_id,kind,logical_id,request_digest,stage,created,updated) VALUES(?,'create',?,?,'creating',?,?)`, i.OperationID, id, digest, now, now)
		if clientDigest != nil {
			tx.exec(`INSERT INTO client_creates(operation_id,client_digest) VALUES(?,?)`, i.OperationID, clientDigest)
		}
		tx.exec(`INSERT INTO create_intents VALUES(?,?,?,?,?,?)`, i.OperationID, i.Instance, i.Kind, i.Namespace, cwd, reserved)
		v.Dispatch, v.Stage = true, "creating"
		return tx.err
	})
	return committedValue(v, err)
}

// CommitCreate is called with identity evidence obtained from the actual
// create response, never with a discovery candidate. Ownership, the receipt
// and publication are committed atomically. An identical late reply is safe.
func (s *Store) CommitCreate(ctx context.Context, op, instance string, m driver.Metadata) (Logical, error) {
	return s.recordCreate(ctx, op, instance, m, publishCreate)
}

type createAction uint8

const (
	publishCreate createAction = iota
	reserveDraft
	publishDraftTail
)

func (s *Store) recordCreate(ctx context.Context, op, instance string, m driver.Metadata, action createAction) (v Logical, err error) {
	if err = validate(instance, m); err != nil {
		return
	}
	err = s.write(ctx, func(tx *writeTx) error {
		var id, stage, receipt string
		var key sql.NullString
		e := tx.raw.QueryRowContext(ctx, `SELECT logical_id,stage,target_native,native_receipt FROM operations WHERE kind='create' AND operation_id=?`, op).Scan(&id, &stage, &key, &receipt)
		if e != nil {
			return e
		}
		native := keyID(m.Key)
		if key.Valid && key.String != native {
			return ErrConflict
		}
		if stage == "bound" {
			if action != publishCreate || !key.Valid {
				return ErrConflict
			}
			v = tx.logical(id)
			return tx.err
		}
		if stage != "creating" && (action == reserveDraft || stage != "create_unknown") {
			return ErrConflict
		}
		var expect, kind, ns, cwd, r string
		e = tx.raw.QueryRowContext(ctx, `SELECT instance,driver,namespace,cwd,reserved_key FROM create_intents WHERE operation_id=?`, op).Scan(&expect, &kind, &ns, &cwd, &r)
		if e != nil {
			return e
		}
		path, lease := piReservation(m.Key)
		if expect != instance || kind != m.Key.Kind || ns != m.Key.Namespace || cwd != canon(m.CWD) || (r != "" && r != native && r != path) {
			return ErrConflict
		}
		if strings.HasPrefix(r, pathTag) {
			if receipt == "" || receipt != lease {
				return ErrConflict
			}
			// A different header, inode or locator was actually observed
			// during this reservation. Do not clear its quarantine just
			// because the expected file is now back at the expected path.
			tx.require(false, ErrConflict, `SELECT EXISTS(SELECT 1 FROM uncertain_candidates WHERE operation_id=? AND native_key<>?)`, op, native)
		} else if action != publishCreate || key.Valid {
			return ErrConflict
		}
		if action == publishDraftTail {
			if !key.Valid {
				return ErrConflict
			}
			tx.require(true, ErrUnresolved, hasDispatchedTail, id)
			if tx.err != nil {
				return tx.err
			}
		}
		if action == reserveDraft {
			if _, found := tx.findOwner(native); found {
				return ErrOwnership
			}
			tx.require(true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM logical_sessions WHERE logical_id=? AND state='creating' AND cwd=?)`, id, cwd)
			if !key.Valid {
				tx.update(`UPDATE operations SET target_native=?,updated=? WHERE operation_id=? AND target_native IS NULL`, native, time.Now().UnixMilli(), op)
			}
			return tx.err
		}
		if e = tx.attach(id, instance, m); e != nil {
			return e
		}
		tx.exec(`UPDATE operations SET stage='bound',target_native=?,updated=? WHERE operation_id=?`, native, time.Now().UnixMilli(), op)
		tx.exec(`DELETE FROM create_intents WHERE operation_id=?`, op)
		v = tx.logical(id)
		return tx.err
	})
	return committedValue(v, err)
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
	return s.write(ctx, func(tx *writeTx) error {
		tx.update(`UPDATE operations SET stage='not_written',updated=? WHERE operation_id=? AND kind='create' AND target_native IS NULL`, time.Now().UnixMilli(), op)
		tx.update(`DELETE FROM create_intents WHERE operation_id=?`, op)
		return tx.err
	})
}

// DiscardEmptyCreate closes a path reservation after the owning actor proved
// it removed its own never-published empty shell. This is not 'not_written':
// the native process did run. A replay still may not dispatch.
func (s *Store) DiscardEmptyCreate(ctx context.Context, op string) error {
	// Take the scan lock before the writer, as in ObserveScan. No scan may
	// publish between releasing the reservation and retiring its snapshots.
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	var discardedNS string
	err := s.write(ctx, func(tx *writeTx) error {
		if err := tx.checkDraftDiscard(op); err != nil {
			return err
		}
		// Removing our own file cannot disambiguate another native key a
		// concurrent reader observed. Never cascade-delete such evidence.
		if readOne(tx, scalar[bool], hasDraftCandidates, op) {
			tx.update(`UPDATE operations SET stage='create_unknown',updated=? WHERE operation_id=? AND kind='create' AND stage='creating'`, time.Now().UnixMilli(), op)
			return tx.err
		}
		tx.update(`UPDATE operations SET stage='discarded_empty',updated=? WHERE operation_id=? AND kind='create' AND stage='creating'`, time.Now().UnixMilli(), op)
		discardedNS = readOne(tx, scalar[string], `DELETE FROM create_intents WHERE operation_id=? RETURNING namespace`, op)
		return tx.err
	})
	if err == nil && discardedNS != "" {
		// Any alias could have read the shell or a competing key before
		// removal. Retire pending absence probes as well as active walks.
		for scope, p := range s.scans {
			if scope.namespace == discardedNS {
				p.rows = nil
			}
		}
	}
	return err
}

// ReservedPathPending also works before there is a header from which a
// NativeKey could be authenticated. It can deny access, never authorize it.
func (s *Store) ReservedPathPending(ctx context.Context, ns, rel string) (bool, error) {
	if !validReservedPath(rel) {
		return false, ErrConflict
	}
	return scalar[bool](s.rd.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM create_intents WHERE driver='pi' AND namespace=? AND reserved_key=?)`, ns, pathTag+rel))
}

// CreatePending checks the same durable fence used by discovery. A missing
// owner row alone isn't sufficient to authorize direct access by file.
func (s *Store) CreatePending(ctx context.Context, m driver.Metadata) (bool, error) {
	return blocked(ctx, s.rd, m)
}

const intentSelect = `SELECT i.operation_id,o.logical_id,i.instance,i.driver,i.namespace,i.cwd,i.reserved_key,o.native_receipt,o.target_native,
	o.kind='create' AND o.stage IN ('creating','create_unknown') AND l.state='creating' AND l.cwd=i.cwd
	FROM create_intents i JOIN operations o USING(operation_id) JOIN logical_sessions l USING(logical_id)`

func (s *Store) PendingCreates(ctx context.Context) ([]Intent, error) {
	return collect(ctx, s.rd, []Intent{}, func(r row) (Intent, error) {
		i, key, err := scanIntent(r)
		i.Received = key
		return i, err
	}, intentSelect+` ORDER BY i.operation_id`)
}

// DraftReceipt is an exact, still-unpublished response, never a scan candidate.
func (s *Store) DraftReceipt(ctx context.Context, id string) (Intent, error) {
	i, key, err := scanIntent(s.rd.QueryRowContext(ctx, intentSelect+` WHERE o.logical_id=? AND o.target_native IS NOT NULL`, id))
	i.Received = key
	return i, err
}

func scanIntent(r row) (Intent, *driver.NativeKey, error) {
	var i Intent
	var reserved, receipt string
	var target sql.NullString
	var active bool
	if e := r.Scan(&i.OperationID, &i.LogicalID, &i.Instance, &i.Kind, &i.Namespace, &i.CWD, &reserved, &receipt, &target, &active); e != nil {
		return Intent{}, nil, e
	}
	if !active || i.Instance == "" || !valid(i.Instance, 256) {
		return Intent{}, nil, ErrConflict
	}
	if rel, ok := strings.CutPrefix(reserved, pathTag); ok {
		if i.Kind != "pi" || !validReservedPath(rel) {
			return Intent{}, nil, ErrConflict
		}
		i.ReservedPath = rel
	} else if reserved != "" {
		i.Reserved = i.decodeKey(reserved)
		if i.Reserved == nil {
			return Intent{}, nil, ErrConflict
		}
	}
	if !target.Valid {
		return i, nil, nil
	}
	k := i.decodeKey(target.String)
	if k == nil || i.ReservedPath == "" {
		return Intent{}, nil, ErrConflict
	}
	path, lease := piReservation(*k)
	if path != reserved || lease != receipt {
		return Intent{}, nil, ErrConflict
	}
	return i, k, nil
}

func (i Intent) decodeKey(raw string) *driver.NativeKey {
	var a [4]string
	if json.Unmarshal([]byte(raw), &a) != nil {
		return nil
	}
	k := driver.NativeKey{Kind: a[0], Namespace: a[1], ID: a[2], Discriminator: a[3]}
	if !validKey(k) || k.Kind != i.Kind || k.Namespace != i.Namespace || keyID(k) != raw {
		return nil
	}
	return &k
}
