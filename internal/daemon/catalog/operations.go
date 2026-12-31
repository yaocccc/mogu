package catalog

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

var ErrUnresolved = errors.New("operation requires reconciliation")

// Operation contains routing metadata only. Receipt is a native identifier,
// never a response envelope. Kind and Intent are encoded together in the SQL
// kind column; creation records have their own stages.
type Operation struct {
	ID, LogicalID, Kind, Route, Thinking, Intent, State, Receipt, Reason string
	NotDelivered                                                         bool
	Delegated                                                            bool   // submit from the owning parent, not direct user input
	ResultDigest                                                         string // keyed locator in native history, never the reply itself
	EvidenceAfter                                                        int64  // Native terminal evidence must postdate dispatch; registration until dispatched.
}

func metadataToken(s string, max int) bool {
	return valid(s, max) && strings.IndexFunc(s, unicode.IsControl) < 0
}

const opSelect = `SELECT operation_id,logical_id,kind,coalesce(dispatched_at,created),route,thinking,stage,native_receipt,error_category,request_digest,tail_fenced,delegated,result_digest FROM operations`
const unresolvedSubmit = `(stage='unknown' OR (stage='accepted' AND error_category='terminal_unknown'))`

const submitKinds = `('submit:next','submit:steer')`

func scanOperation(r row) (Operation, []byte, error) {
	var op Operation
	var digest, result []byte
	var fenced bool
	if err := r.Scan(&op.ID, &op.LogicalID, &op.Kind, &op.EvidenceAfter, &op.Route, &op.Thinking, &op.State, &op.Receipt, &op.Reason, &digest, &fenced, &op.Delegated, &result); err != nil {
		return Operation{}, nil, err
	}
	op.ResultDigest = string(result)
	if op.Kind == "create" {
		if fenced && op.State == "create_unknown" {
			op.State = "acknowledged"
		}
		op.Receipt = "" // Internal lease evidence is not a client-facing native receipt.
	} else {
		k, i, _ := strings.Cut(op.Kind, ":")
		if k != "submit" || !isIntent(i) {
			return Operation{}, nil, ErrConflict
		}
		op.Kind, op.Intent = k, i
		switch op.State {
		case "not_delivered":
			op.State, op.NotDelivered = "failed", true
		case "interrupted_unsent":
			op.NotDelivered = true
		}
	}
	return op, digest, nil
}
func operation(r row) (Operation, error) {
	op, _, err := scanOperation(r)
	return op, err
}

func isIntent(i string) bool { return i == "next" || i == "steer" }

const operationByID = opSelect + ` WHERE operation_id=?`

func (tx *writeTx) operation(id string) Operation {
	return readOne(tx, operation, operationByID, id)
}

// Operation looks up an operation record by ID. Never interpret an existing
// record as permission to dispatch, even when interrupted before native delivery.
func (s *Store) Operation(ctx context.Context, id string) (Operation, error) {
	return operation(s.rd.QueryRowContext(ctx, operationByID, id))
}

// DelegatedOperation includes steers and older receipts, even after an empty
// draft disappears from the session list. Check both origin and ownership in
// the same read; user inputs and internal creates must look like missing IDs.
func (s *Store) DelegatedOperation(ctx context.Context, parent, id string) (Operation, error) {
	return operation(s.rd.QueryRowContext(ctx, operationByID+` AND delegated=1 AND kind IN `+submitKinds+`
		AND EXISTS (SELECT 1 FROM sessions WHERE logical_id=operations.logical_id AND delegated_by=?)`, id, parent))
}

// SubmitOperation limits public receipt lookups to client submissions.
// Internal creation records are indistinguishable from missing operations.
func (s *Store) SubmitOperation(ctx context.Context, id string) (Operation, error) {
	return operation(s.rd.QueryRowContext(ctx, operationByID+` AND kind IN `+submitKinds, id))
}

// Only a primary dispatch owns a result and can be interrupted. Injected
// messages share its execution, even when the parent sent the injection.
func (s *Store) LastDelegation(ctx context.Context, child string) (Operation, error) {
	return operation(s.rd.QueryRowContext(ctx, opSelect+` WHERE logical_id=? AND delegated=1 AND kind='submit:next' ORDER BY rowid DESC LIMIT 1`, child))
}

// ArchiveSubagent verifies ownership, the latest dispatch, subsequent user
// input and outstanding deliveries in one write. Only delegated steers share
// the primary dispatch: a user steer can start an independent native request.
func (s *Store) ArchiveSubagent(ctx context.Context, parent, child, dispatch string) error {
	return updateOne(s.db.ExecContext(ctx, `UPDATE sessions SET hidden=1
		WHERE logical_id=? AND delegated_by=? AND state='visible' AND `+restorable+`
		AND (SELECT operation_id=? AND delegated=1 AND stage IN ('completed','failed','not_delivered','interrupted_unsent')
			FROM operations WHERE logical_id=sessions.logical_id AND kind IN `+submitKinds+`
			AND (kind='submit:next' OR delegated=0) ORDER BY rowid DESC LIMIT 1)
		AND NOT EXISTS(SELECT 1 FROM operations WHERE logical_id=sessions.logical_id AND `+outstandingOperation+`)`,
		child, parent, dispatch))
}

// SetResultDigest records the Store.Digest of the delegated result.
func (s *Store) SetResultDigest(ctx context.Context, opID string, digest []byte) error {
	if len(digest) != sha256.Size {
		return ErrConflict
	}
	return updateOne(s.db.ExecContext(ctx, `UPDATE operations SET result_digest=? WHERE operation_id=? AND delegated=1`, digest, opID))
}

func (prev Operation) matchesSubmit(op Operation, sum, digest []byte) bool {
	return prev.Kind == "submit" && prev.LogicalID == op.LogicalID && prev.Route == op.Route &&
		prev.Thinking == op.Thinking && prev.Delegated == op.Delegated && hmac.Equal(sum, digest)
}

// LookupSubmission authenticates a replay without opening a write transaction.
func (s *Store) LookupSubmission(ctx context.Context, op Operation, fingerprint []byte) (Operation, error) {
	prev, sum, err := scanOperation(s.rd.QueryRowContext(ctx, operationByID, op.ID))
	if err != nil {
		return Operation{}, err
	}
	if !prev.matchesSubmit(op, sum, s.Digest(fingerprint)) {
		return Operation{}, ErrConflict
	}
	return prev, nil
}

// RegisterOperation checks idempotency *before* mutable preconditions. The
// actor supplies the same canonical payload on retries. Neither the payload
// nor an unkeyed digest of it may cross the SQL boundary.
func (s *Store) RegisterOperation(ctx context.Context, op Operation, fingerprint []byte) (Operation, bool, error) {
	op.State = cmp.Or(op.State, "registered")
	op.Kind = cmp.Or(op.Kind, "submit")
	if op.State != "registered" || op.Kind != "submit" || !isIntent(op.Intent) || len(fingerprint) == 0 ||
		op.NotDelivered || op.ResultDigest != "" || op.Receipt != "" || op.Reason != "" || op.ID == "" || !metadataToken(op.ID, 256) ||
		op.LogicalID == "" || !valid(op.LogicalID, 256) || op.Route == "" ||
		!metadataToken(op.Route, 8192) || !metadataToken(op.Thinking, 256) {
		return Operation{}, false, ErrConflict
	}
	digest := s.Digest(fingerprint)
	var saved Operation
	var fresh bool
	err := s.write(ctx, func(tx *writeTx) error {
		prev, sum, err := scanOperation(tx.raw.QueryRowContext(ctx, operationByID, op.ID))
		if err == nil {
			if !prev.matchesSubmit(op, sum, digest) {
				return ErrConflict
			}
			saved = prev
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if op.Delegated {
			// An archive may win while the caller resolves a route off-actor.
			tx.require(true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM sessions WHERE logical_id=? AND hidden=0 AND delegated_by IS NOT NULL AND `+delegationSession+`)`, op.LogicalID)
		} else {
			tx.require(true, sql.ErrNoRows, `SELECT EXISTS(SELECT 1 FROM sessions WHERE logical_id=?)`, op.LogicalID)
		}
		tx.requireKnownCreation(op.LogicalID)
		now := time.Now().UnixMilli()
		tx.exec(`INSERT INTO operations(operation_id,logical_id,kind,route,thinking,stage,request_digest,delegated,created,updated) VALUES(?,?,?,?,?,?,?,?,?,?)`, op.ID, op.LogicalID, "submit:"+op.Intent, op.Route, op.Thinking, op.State, digest, op.Delegated, now, now)
		op.EvidenceAfter = now
		saved, fresh = op, true
		return tx.err
	})
	if err != nil {
		return Operation{}, false, err
	}
	return saved, fresh, nil
}

// A new operation needs a known owner, not a verdict on past submissions.
// Destructive mutations still require the stronger tail check below.
func (tx *writeTx) requireKnownCreation(id string) {
	tx.require(false, ErrUnresolved, `SELECT EXISTS(SELECT 1 FROM operations WHERE logical_id=? AND kind='create' AND (stage='create_unknown' OR tail_fenced=1))`, id)
}

func (tx *writeTx) requireResolved(id string) {
	if tx.err == nil {
		tx.err = noUncertainDelivery(tx.ctx, tx.raw, id)
	}
}

func noUncertainDelivery(ctx context.Context, q reader, id string) error {
	return checkPredicate(ctx, q, false, ErrUnresolved, `SELECT EXISTS(SELECT 1 FROM operations WHERE logical_id=? AND (tail_fenced=1 OR (kind IN `+submitKinds+` AND `+unresolvedSubmit+`) OR (kind='create' AND stage='create_unknown')))`, id)
}

func validTransition(o Operation, to, reason string) bool {
	if o.Kind != "submit" {
		return false
	}
	switch o.State {
	case "registered":
		return to == "send_attempting" || to == "failed"
	case "send_attempting":
		return to == "accepted" || to == "unknown" || to == "failed"
	case "accepted":
		// Losing the process after acceptance does not revoke its receipt.
		return to == "completed" || to == "failed" || to == "acknowledged" && o.Reason == "terminal_unknown" ||
			to == "accepted" && reason == "terminal_unknown" && o.Reason != reason
	case "unknown":
		return to == "accepted" || to == "failed" || to == "acknowledged"
	default:
		return false
	}
}

// AdvanceOperation is a compare-and-swap, not an idempotent grant. Even a
// duplicate successful transition must not hand a second caller a send permit.
func (s *Store) AdvanceOperation(ctx context.Context, id, from, to, receipt, reason string) (Operation, error) {
	if len(reason) > 128 || !driver.ValidReceiptToken(reason) || !driver.ValidReceiptToken(receipt) {
		return Operation{}, ErrConflict
	}
	var saved Operation
	err := s.write(ctx, func(tx *writeTx) error {
		o := tx.operation(id)
		if o.State != from || !validTransition(o, to, reason) {
			return ErrConflict
		}
		if to == "acknowledged" {
			tx.fenceTail(o)
		}
		if to == "send_attempting" {
			tx.requireKnownCreation(o.LogicalID)
			now := time.Now().UnixMilli()
			tx.update(`UPDATE operations SET dispatched_at=? WHERE operation_id=?`, now, o.ID)
		}
		if receipt != "" {
			// No native receipt can be minted before dispatch or by a human acknowledgement.
			if from == "registered" || to == "acknowledged" || o.Receipt != "" && o.Receipt != receipt {
				return ErrConflict
			}
			o.Receipt = receipt
		}
		if from == "unknown" && to == "accepted" {
			// Offline evidence that the native side accepted input is not
			// evidence that the task is no longer running.
			o.Reason = "terminal_unknown"
		} else if to != "acknowledged" {
			o.Reason = reason
		}
		saved = o
		saved.State = to
		// Before acceptance, only a definitive rejection can fail a send.
		// Persist that distinction even when two failures share a reason.
		if to == "failed" && (from == "registered" || from == "send_attempting") {
			saved.NotDelivered = true
			to = "not_delivered"
		}
		return tx.saveOp(o, to, o.Receipt, o.Reason)
	})
	return committedValue(saved, err)
}

func (tx *writeTx) saveOp(o Operation, to, receipt, reason string) error {
	tx.update(`UPDATE operations SET stage=?,native_receipt=?,error_category=?,updated=? WHERE operation_id=? AND stage=?`, to, receipt, reason, time.Now().UnixMilli(), o.ID, o.State)
	return tx.err
}

// RecoverOperations is run once by the exclusive daemon owner before serving
// requests. An acknowledged send is never downgraded to unacknowledged. A
// missing terminal event is not proof of native success or non-delivery.
func (s *Store) RecoverOperations(ctx context.Context) error {
	return s.write(ctx, func(tx *writeTx) error {
		tx.exec(`UPDATE operations SET stage=CASE stage WHEN 'send_attempting' THEN 'unknown' WHEN 'accepted' THEN 'accepted' ELSE 'interrupted_unsent' END,error_category=CASE stage WHEN 'accepted' THEN 'terminal_unknown' ELSE 'daemon_restarted' END,updated=? WHERE kind IN `+submitKinds+` AND (stage IN ('registered','send_attempting') OR (stage='accepted' AND error_category<>'terminal_unknown'))`, time.Now().UnixMilli())
		return tx.err
	})
}

const pendingOperation = `((` + pendingCreate + ` AND tail_fenced=0) OR (kind IN ` + submitKinds + ` AND stage IN ` + inFlightSubmitStages + `))`

// Acknowledged operations may still fence the native tail even after they
// disappear from PendingOperations. Keep those children visible to the parent.
const outstandingOperation = `(tail_fenced=1 OR ` + pendingOperation + `)`

func (s *Store) HasOutstandingOperations(ctx context.Context, id string) (bool, error) {
	return scalar[bool](s.rd.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operations WHERE logical_id=? AND `+outstandingOperation+`)`, id))
}

func (s *Store) PendingOperations(ctx context.Context, id string) ([]Operation, error) {
	return collect(ctx, s.rd, []Operation{}, operation, opSelect+` WHERE logical_id=? AND `+pendingOperation+` ORDER BY rowid`, id)
}
