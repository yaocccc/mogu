package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Intent is persisted before dispatching a native create. LogicalID is
// assigned by the store and returned in PendingCreates. Reserved, when provided, is an exact identity,
// not a guess based on a displayed title or the newest file in the directory.
type Intent struct {
	OperationID, LogicalID, Instance, Kind, Namespace, CWD string
	Reserved                                               *driver.NativeKey
	ProjectCWD                                             string `json:",omitempty"` // defaults to CWD; never used for native dispatch
	// ReservedPath is a trusted, canonical path relative to a native namespace.
	// It fences publication but is not evidence of a file, object or native ID.
	ReservedPath string `json:",omitempty"`
	// Received is private recovery evidence from PendingCreates, not a reservation.
	Received *driver.NativeKey `json:"-"`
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
	project := cwd
	if i.ProjectCWD != "" {
		project = canon(i.ProjectCWD)
		if project == "" {
			return v, errors.New("invalid project directory")
		}
	}
	if i.OperationID == "" || !valid(i.OperationID, 256) || i.LogicalID != "" || i.Instance == "" || !valid(i.Instance, 256) || i.Kind == "" || !valid(i.Kind, 128) || i.Namespace == "" || !valid(i.Namespace, 8192) || cwd == "" {
		return v, errors.New("invalid native creation intent")
	}
	if i.Received != nil {
		return v, ErrConflict
	}
	rel := i.ReservedPath
	codec := s.format.Policy(i.Kind).Locator
	reserved := ""
	if i.Reserved != nil {
		if rel != "" || !validKey(*i.Reserved) || i.Reserved.Kind != i.Kind || i.Reserved.Namespace != i.Namespace {
			return v, ErrConflict
		}
		if codec != nil {
			var ok bool
			if rel, _, ok = locate(codec, *i.Reserved); !ok {
				return v, ErrConflict
			}
		}
		reserved = keyID(*i.Reserved)
	} else if rel != "" {
		if reserved, err = encodePath(codec, rel); err != nil {
			return v, err
		}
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
		if i.Reserved != nil {
			if _, found := tx.findOwner(reserved); found {
				return ErrOwnership
			}
		}
		if err := tx.checkReservations(i, cwd, rel); err != nil {
			return err
		}
		id = tx.create(i.CWD, project, "", nil)
		v.Logical = tx.logical(id)
		if v.CWD != cwd {
			return ErrConflict
		}
		now := time.Now().UnixMilli()
		// Bind nil explicitly: a nil []byte may be stored as an empty blob.
		var client, result any
		if clientDigest != nil {
			client, result = clientDigest, "pending"
		}
		tx.exec(`INSERT INTO operations(operation_id,kind,logical_id,request_digest,stage,client_digest,client_result,intent_instance,intent_driver,intent_namespace,intent_cwd,reserved_key,created,updated)
			VALUES(?,'create',?,?,'creating',?,?,?,?,?,?,?,?,?)`, i.OperationID, id, digest, client, result, i.Instance, i.Kind, i.Namespace, cwd, reserved, now, now)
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
		var id, stage, receipt, expect, kind, ns, cwd, r string
		var key sql.NullString
		e := tx.raw.QueryRowContext(ctx, `SELECT logical_id,stage,target_native,native_receipt,intent_instance,intent_driver,intent_namespace,intent_cwd,reserved_key FROM operations WHERE kind='create' AND operation_id=?`, op).Scan(&id, &stage, &key, &receipt, &expect, &kind, &ns, &cwd, &r)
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
		path, lease := tx.format.reservation(m.Key)
		if expect != instance || kind != m.Key.Kind || ns != m.Key.Namespace || cwd != canon(m.CWD) || (r != "" && r != native && r != path) {
			return ErrConflict
		}
		if r != "" && r == path {
			if receipt == "" || receipt != lease {
				return ErrConflict
			}
			// A different header, object or locator was actually observed
			// during this reservation. Do not clear its quarantine just
			// because the expected file is now back at the expected path.
			tx.require(false, ErrConflict, `SELECT EXISTS(SELECT 1 FROM operations o, json_each(o.uncertain_keys) c WHERE o.operation_id=? AND c.value<>?)`, op, native)
		} else if action != publishCreate || key.Valid || receipt != "" {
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
			tx.require(true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM sessions WHERE logical_id=? AND state='creating' AND cwd=?)`, id, cwd)
			if !key.Valid {
				tx.update(`UPDATE operations SET target_native=?,updated=? WHERE operation_id=? AND target_native IS NULL`, native, time.Now().UnixMilli(), op)
			}
			return tx.err
		}
		if e = tx.attach(id, instance, m); e != nil {
			return e
		}
		// Leaving the pending stages ends the intent and its quarantine.
		tx.exec(`UPDATE operations SET stage='bound',target_native=?,uncertain_keys=NULL,updated=? WHERE operation_id=?`, native, time.Now().UnixMilli(), op)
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
		tx.update(`UPDATE operations SET stage='not_written',uncertain_keys=NULL,updated=? WHERE operation_id=? AND target_native IS NULL AND `+pendingCreate, time.Now().UnixMilli(), op)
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
		discardedNS = readOne(tx, scalar[string], `UPDATE operations SET stage='discarded_empty',uncertain_keys=NULL,updated=? WHERE operation_id=? AND kind='create' AND stage='creating' RETURNING intent_namespace`, time.Now().UnixMilli(), op)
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
func (s *Store) ReservedPathPending(ctx context.Context, kind, ns, rel string) (bool, error) {
	path, err := encodePath(s.format.Policy(kind).Locator, rel)
	if err != nil {
		return false, err
	}
	return scalar[bool](s.rd.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operations WHERE intent_driver=? AND intent_namespace=? AND reserved_key=? AND `+pendingCreate+`)`, kind, ns, path))
}

// CreatePending checks the same durable fence used by discovery. A missing
// owner row alone isn't sufficient to authorize direct access by file.
func (s *Store) CreatePending(ctx context.Context, m driver.Metadata) (bool, error) {
	path, lease := s.format.reservation(m.Key)
	return s.format.blocked(ctx, s.rd, m, keyID(m.Key), path, lease)
}

// intentSelect lists active creation intents. Callers append further
// conditions with AND; the pending predicate selects the partial index.
const intentSelect = `SELECT o.operation_id,o.logical_id,o.intent_instance,o.intent_driver,o.intent_namespace,o.intent_cwd,l.project_cwd,o.reserved_key,o.native_receipt,o.target_native,
	l.state='creating' AND l.cwd=o.intent_cwd
	FROM operations o JOIN sessions l USING(logical_id) WHERE o.kind='create' AND o.stage IN ('creating','create_unknown')`

func (s *Store) PendingCreates(ctx context.Context) ([]Intent, error) {
	// +o.operation_id keeps SQLite on the empty-at-rest pending_creates partial
	// index instead of walking the full operations primary-key index in order.
	return collect(ctx, s.rd, []Intent{}, func(r row) (Intent, error) {
		i, key, err := s.format.scanIntent(r)
		i.Received = key
		return i, err
	}, intentSelect+` ORDER BY +o.operation_id`)
}

// DraftReceipt is an exact, still-unpublished response, never a scan candidate.
func (s *Store) DraftReceipt(ctx context.Context, id string) (Intent, error) {
	i, key, err := s.format.scanIntent(s.rd.QueryRowContext(ctx, intentSelect+` AND o.logical_id=? AND o.target_native IS NOT NULL`, id))
	i.Received = key
	return i, err
}

func (f indexFormat) scanIntent(r row) (Intent, *driver.NativeKey, error) {
	var i Intent
	var reserved, receipt string
	var target sql.NullString
	var active bool
	if e := r.Scan(&i.OperationID, &i.LogicalID, &i.Instance, &i.Kind, &i.Namespace, &i.CWD, &i.ProjectCWD, &reserved, &receipt, &target, &active); e != nil {
		return Intent{}, nil, e
	}
	if !active || i.Instance == "" || !valid(i.Instance, 256) {
		return Intent{}, nil, ErrConflict
	}
	if err := f.decodeReservation(&i, reserved, receipt); err != nil {
		return Intent{}, nil, err
	}
	if !target.Valid {
		return i, nil, nil
	}
	k := i.decodeKey(target.String)
	if k == nil || i.ReservedPath == "" {
		return Intent{}, nil, ErrConflict
	}
	path, lease := f.reservation(*k)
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
