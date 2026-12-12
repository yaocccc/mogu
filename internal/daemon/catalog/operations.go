package catalog

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"
)

var (
	ErrSelectionConflict = errors.New("selection_conflict")
	ErrUnresolved        = errors.New("operation requires reconciliation")
)

// Operation contains routing metadata only. Receipt is a native identifier,
// never a response envelope. Kind and Intent are encoded together in the SQL
// kind column; creation records retain their original schema and stages.
type Operation struct {
	OriginID                                                             string // Set only when dispatched to an independent destination.
	LocalRoute                                                           bool   // Registration option. The canonical fingerprint includes it.
	ID, LogicalID, Kind, Route, Thinking, Intent, State, Receipt, Reason string
	Version                                                              uint64
	EvidenceAfter                                                        int64 // native terminal must be later than dispatch (registration for older rows)
}

func metadataToken(s string, max int) bool {
	return valid(s, max) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (s *Store) SelectRoute(ctx context.Context, id, route, thinking string, expected uint64) (Logical, error) {
	if id == "" || route == "" || !metadataToken(route, 8192) || !metadataToken(thinking, 256) {
		return Logical{}, ErrConflict
	}
	if expected >= math.MaxInt64 {
		return Logical{}, ErrSelectionConflict
	}
	var l Logical
	err := s.write(ctx, func(tx *sql.Tx) error {
		var err error
		l, err = get(ctx, tx, id)
		if err != nil {
			return err
		}
		if l.SelectionVersion != expected {
			return ErrSelectionConflict
		}
		if err = updateOne(tx.ExecContext(ctx, `UPDATE logical_sessions SET selected_route=?,selected_thinking=?,selection_version=selection_version+1 WHERE logical_id=? AND selection_version=?`, route, thinking, id, expected)); err != nil {
			return err
		}
		l.SelectedRoute, l.Thinking, l.SelectionVersion = route, thinking, expected+1
		return nil
	})
	if err != nil {
		return Logical{}, err
	}
	return l, nil
}

const opSelect = `SELECT operation_id,logical_id,coalesce((SELECT origin_id FROM native_dispatch WHERE operation_id=operations.operation_id),''),kind,coalesce((SELECT dispatched FROM native_dispatch WHERE operation_id=operations.operation_id),(SELECT x.dispatched FROM turn_targets x WHERE x.operation_id=operations.operation_id),created),route,thinking,expected_version,stage,native_receipt,error_category,request_digest,coalesce((SELECT c.result FROM client_creates c WHERE c.operation_id=operations.operation_id),''),EXISTS(SELECT 1 FROM tail_fences t WHERE t.logical_id=operations.logical_id AND t.operation_id=operations.operation_id) FROM operations`
const unconfirmedCreate = `EXISTS(SELECT 1 FROM client_creates c WHERE c.operation_id=operations.operation_id AND c.result<>'opened')`
const unresolvedSubmit = `(stage='unknown' OR (stage='accepted' AND error_category='terminal_unknown'))`
const submitKinds = `('submit:next','submit:steer','submit:followUp')`

func scanOperation(r row) (Operation, []byte, error) {
	var op Operation
	var digest []byte
	var createResult string
	var fenced bool
	if err := r.Scan(&op.ID, &op.LogicalID, &op.OriginID, &op.Kind, &op.EvidenceAfter, &op.Route, &op.Thinking, &op.Version, &op.State, &op.Receipt, &op.Reason, &digest, &createResult, &fenced); err != nil {
		return Operation{}, nil, err
	}
	if op.Kind == "create" {
		if op.State == "bound" || op.State == "creating" {
			switch createResult {
			case "unconfirmed":
				op.State = "create_unknown"
			case "pending":
				op.State = "creating"
			}
		}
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
	}
	return op, digest, nil
}
func isIntent(i string) bool { return i == "next" || i == "steer" || i == "followUp" }
func readOperation(ctx context.Context, q reader, id string) (Operation, []byte, error) {
	return scanOperation(q.QueryRowContext(ctx, opSelect+` WHERE operation_id=?`, id))
}

// Operation also finds creationIds. Never interpret an existing record as
// permission to dispatch, even when it was interrupted before native delivery.
func (s *Store) Operation(ctx context.Context, id string) (Operation, error) {
	op, _, err := readOperation(ctx, s.db, id)
	return op, err
}

// RegisterOperation checks idempotency *before* mutable preconditions. The
// actor supplies the same canonical payload on retries. Neither the payload
// nor an unkeyed digest of it may cross the SQL boundary.
func (s *Store) RegisterOperation(ctx context.Context, op Operation, fingerprint []byte) (Operation, bool, error) {
	if op.State == "" {
		op.State = "registered"
	}
	if op.Kind == "" {
		op.Kind = "submit"
	}
	canRegister := op.State == "registered" || op.State == "queued" && op.Intent == "next"
	if !canRegister || op.Kind != "submit" || !isIntent(op.Intent) || len(fingerprint) == 0 ||
		op.Receipt != "" || op.Reason != "" || op.ID == "" || !metadataToken(op.ID, 256) ||
		op.LogicalID == "" || !valid(op.LogicalID, 256) || op.Route == "" ||
		!metadataToken(op.Route, 8192) || !metadataToken(op.Thinking, 256) {
		return Operation{}, false, ErrConflict
	}
	digest := s.Digest(fingerprint)
	var saved Operation
	var fresh bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		prev, sum, err := readOperation(ctx, tx, op.ID)
		if err == nil {
			if prev.Kind != op.Kind || prev.SubmittedID() != op.LogicalID || prev.Route != op.Route ||
				prev.Thinking != op.Thinking || prev.Intent != op.Intent || prev.Version != op.Version || !hmac.Equal(sum, digest) {
				return ErrConflict
			}
			saved = prev
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		l, err := get(ctx, tx, op.LogicalID)
		if err != nil {
			return err
		}
		if !op.LocalRoute && (l.SelectionVersion != op.Version || l.SelectedRoute != op.Route || l.Thinking != op.Thinking) {
			return ErrSelectionConflict
		}
		// Enqueuing next is not a dispatch permit. Preserve normal in-flight
		// queueing during a handoff, but never admit new work past known
		// delivery uncertainty or a persistent tail fence.
		if op.State == "queued" {
			err = noUncertainDelivery(ctx, tx, op.LogicalID)
		} else {
			err = noUnresolved(ctx, tx, op.LogicalID)
		}
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		_, err = tx.ExecContext(ctx, `INSERT INTO operations(operation_id,logical_id,kind,route,thinking,expected_version,stage,request_digest,created,updated) VALUES(?,?,?,?,?,?,?,?,?,?)`, op.ID, op.LogicalID, "submit:"+op.Intent, op.Route, op.Thinking, op.Version, op.State, digest, now, now)
		op.EvidenceAfter = now
		saved, fresh = op, true
		return err
	})
	if err != nil {
		return Operation{}, false, err
	}
	return saved, fresh, nil
}

func noUnresolved(ctx context.Context, q reader, id string) error {
	if err := noUncertainDelivery(ctx, q, id); err != nil {
		return err
	}
	return transferBlocked(ctx, q, id)
}

func (s *Store) CheckDelivery(ctx context.Context, id string) error {
	return noUncertainDelivery(ctx, s.db, id)
}
func noUncertainDelivery(ctx context.Context, q reader, id string) error {
	var blocked bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operations WHERE logical_id=? AND ((kind IN `+submitKinds+` AND `+unresolvedSubmit+`) OR (kind='create' AND (stage='create_unknown' OR stage IN ('bound','creating') AND `+unconfirmedCreate+`)))) OR EXISTS(SELECT 1 FROM tail_fences WHERE logical_id=?)`, id, id).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return ErrUnresolved
	}
	return nil
}

func validTransition(o Operation, to, reason string) bool {
	if o.Kind != "submit" {
		return false
	}
	switch o.State {
	case "registered", "queued":
		return to == "send_attempting" || to == "failed" || o.Intent == "next" && (to == "cancelled" || to == "queued" && o.State == "registered")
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

// machineCode excludes arbitrary prose and JSON (especially raw native error
// strings). Receipts are bounded, opaque IDs selected by the adapter.
func machineCode(s string, limit int) bool {
	if len(s) > limit {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_:-./+@=", r)) {
			return false
		}
	}
	return true
}

// AdvanceOperation is a compare-and-swap, not an idempotent grant. Even a
// duplicate successful transition must not hand a second caller a send permit.
func (s *Store) AdvanceOperation(ctx context.Context, id, from, to, receipt, reason string) (Operation, error) {
	if !machineCode(reason, 128) || !machineCode(receipt, 1024) {
		return Operation{}, ErrConflict
	}
	var saved Operation
	err := s.write(ctx, func(tx *sql.Tx) error {
		o, _, err := readOperation(ctx, tx, id)
		if err != nil {
			return err
		}
		if o.State != from || !validTransition(o, to, reason) {
			return ErrConflict
		}
		// A handoff acceptance must publish its segment and receipt atomically.
		if (from == "send_attempting" || from == "unknown") && to != "acknowledged" {
			stage, err := transferStage(ctx, tx, id)
			if err != nil {
				return err
			}
			if stage != "" {
				return ErrConflict
			}
		}
		if to == "acknowledged" {
			if err := fenceTail(ctx, tx, o); err != nil {
				return err
			}
		}
		if to == "send_attempting" {
			if err := noUnresolved(ctx, tx, o.LogicalID); err != nil {
				return err
			}
			now := time.Now().UnixMilli()
			if _, err := tx.ExecContext(ctx, `INSERT INTO native_dispatch(operation_id,dispatched) VALUES(?,?) ON CONFLICT(operation_id) DO UPDATE SET dispatched=excluded.dispatched`, o.ID, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO turn_targets SELECT ?,segment_id,? FROM segments WHERE logical_id=? AND state='open' AND ordinal>0`, o.ID, now, o.LogicalID); err != nil {
				return err
			}
		}
		if receipt != "" {
			// No native receipt can be minted before dispatch or by a human acknowledgement.
			if from == "registered" || from == "queued" || to == "acknowledged" || o.Receipt != "" && o.Receipt != receipt {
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
		o.State = to
		if err = updateOne(tx.ExecContext(ctx, `UPDATE operations SET stage=?,native_receipt=?,error_category=?,updated=? WHERE operation_id=? AND stage=?`, to, o.Receipt, o.Reason, time.Now().UnixMilli(), id, from)); err != nil {
			return err
		}
		saved = o
		return nil
	})
	if err != nil {
		return Operation{}, err
	}
	return saved, nil
}

// RecoverOperations is run once by the exclusive daemon owner before serving
// requests. An acknowledged send is never downgraded to unacknowledged. A
// missing terminal event is not proof of native success or non-delivery.
func (s *Store) RecoverOperations(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE transfers SET result='unknown' WHERE result='attempting'`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE client_creates SET result='unconfirmed' WHERE result='pending'`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE operations SET stage=CASE stage WHEN 'send_attempting' THEN 'unknown' WHEN 'accepted' THEN 'accepted' ELSE 'interrupted_unsent' END,error_category=CASE stage WHEN 'accepted' THEN 'terminal_unknown' ELSE 'daemon_restarted' END,updated=? WHERE kind IN `+submitKinds+` AND (stage IN ('registered','queued','send_attempting') OR (stage='accepted' AND error_category<>'terminal_unknown'))`, time.Now().UnixMilli())
		return err
	})
}

func (s *Store) PendingOperations(ctx context.Context, id string) ([]Operation, error) {
	rows, err := s.db.QueryContext(ctx, opSelect+` WHERE logical_id=? AND ((kind='create' AND (stage IN ('creating','create_unknown') OR stage='bound' AND `+unconfirmedCreate+`) AND NOT EXISTS(SELECT 1 FROM tail_fences t WHERE t.logical_id=operations.logical_id AND t.operation_id=operations.operation_id)) OR (kind IN `+submitKinds+` AND stage IN ('registered','queued','send_attempting','unknown','accepted'))) ORDER BY rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Operation{}
	for rows.Next() {
		o, _, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (o Operation) SubmittedID() string {
	if o.OriginID != "" {
		return o.OriginID
	}
	return o.LogicalID
}

// Redirect moves only not-yet-sent operations. Replays still authenticate
// against the original request, while recovery and native evidence belong
// exclusively to the destination. No session ownership changes.
func (s *Store) Redirect(ctx context.Context, from, to string, ops []Operation) error {
	if from == to || len(ops) == 0 {
		return ErrConflict
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := noUnresolved(ctx, tx, to); err != nil {
			return err
		}
		for _, o := range ops {
			if o.Intent != "next" || o.State != "registered" && o.State != "queued" {
				return ErrConflict
			}
			if err := updateOne(tx.ExecContext(ctx, `UPDATE operations SET logical_id=? WHERE operation_id=? AND logical_id=? AND stage=? AND kind='submit:next'`, to, o.ID, from, o.State)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO native_dispatch(operation_id,origin_id) VALUES(?,?)`, o.ID, from); err != nil {
				return err
			}
		}
		return nil
	})
}
