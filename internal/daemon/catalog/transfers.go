package catalog

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"math"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// SeqRange is inclusive and one-based. Included/Omitted only describe this
// transfer's delta. Missing intervals are not evidence of target coverage.
type SeqRange struct{ First, Last uint64 }
type TransferPlan struct {
	OperationID             string
	RequireUnused           bool     // ephemeral grant condition for a previously bound candidate
	Source                  Segment  // CAS against the current open checkpoint
	SourceTail, TargetStart Boundary // preflight read-back under the writer lock
	SourceEnd               uint64
	Target                  driver.NativeKey
	Included, Omitted       []SeqRange
	Budget, PrefixBytes     int
	PrefixMAC, InputMAC     [32]byte // installation-keyed, computed by Digest before dispatch
}
type Transfer struct {
	TransferPlan
	State, Receipt, MessageID, TargetSegment string
}

// Only typed metadata is serialized; there is no body, envelope, arbitrary map
// or native error text field. State and receipt stay separately queryable.
type mapping struct {
	Source                   Segment
	SourceTail, TargetStart  Boundary
	PrefixBytes              int
	InputMAC                 [32]byte
	MessageID, TargetSegment string
}

func rangesOK(a, b []SeqRange, end uint64) bool {
	if len(a)+len(b) > 8192 {
		return false
	}
	for _, xs := range [][]SeqRange{a, b} {
		var last uint64
		for _, r := range xs {
			if r.First <= last || r.Last < r.First || r.Last > end {
				return false
			}
			last = r.Last
		}
	}
	for i, j := 0, 0; i < len(a) && j < len(b); {
		if a[i].Last < b[j].First {
			i++
		} else if b[j].Last < a[i].First {
			j++
		} else {
			return false
		}
	}
	return true
}
func transferStage(ctx context.Context, q reader, id string) (string, error) {
	var stage string
	err := q.QueryRowContext(ctx, `SELECT coalesce((SELECT result FROM transfers WHERE transfer_id=?),'')`, id).Scan(&stage)
	return stage, err
}
func transferBlocked(ctx context.Context, q reader, id string) error {
	var blocked bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM transfers WHERE logical_id=? AND result IN ('attempting','unknown','accepted'))`, id).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return ErrUnresolved
	}
	return nil
}
func saveOp(ctx context.Context, tx *sql.Tx, o Operation, to, receipt, reason string) error {
	return updateOne(tx.ExecContext(ctx, `UPDATE operations SET stage=?,native_receipt=?,error_category=?,updated=? WHERE operation_id=? AND stage=?`, to, receipt, reason, time.Now().UnixMilli(), o.ID, o.State))
}
func encodeMapping(p TransferPlan, msg, seg string) ([]byte, error) {
	return json.Marshal(mapping{p.Source, p.SourceTail, p.TargetStart, p.PrefixBytes, p.InputMAC, msg, seg})
}

// BeginTransfer is the durable send barrier for one real prefixed prompt. Only
// a successful *first* call grants dispatch. Prepare/claim a target before it.
func (s *Store) BeginTransfer(ctx context.Context, p TransferPlan) error {
	if !validKey(p.Target) || !p.TargetStart.valid() || p.Target == p.Source.Key || p.PrefixBytes <= 0 || p.Budget < p.PrefixBytes || p.Budget > math.MaxInt32 || p.PrefixMAC == [32]byte{} || p.InputMAC == [32]byte{} || !rangesOK(p.Included, p.Omitted, p.SourceEnd) {
		return ErrConflict
	}
	if err := checkProgress(p.Source, p.SourceTail, p.SourceEnd); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		o, _, err := readOperation(ctx, tx, p.OperationID)
		if err != nil {
			return err
		}
		if o.Kind != "submit" || o.Intent != "next" || o.LogicalID != p.Source.LogicalID || (o.State != "registered" && o.State != "queued") {
			return ErrConflict
		}
		if err = noUnresolved(ctx, tx, o.LogicalID); err != nil {
			return err
		}
		var busy bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operations WHERE logical_id=? AND kind IN `+submitKinds+` AND stage IN ('send_attempting','accepted'))`, o.LogicalID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return ErrUnresolved
		}
		g, err := currentSegment(ctx, tx, o.LogicalID)
		if err != nil {
			return err
		}
		if g != p.Source {
			return ErrConflict
		}
		if err = requireAvailable(ctx, tx, o.LogicalID, g.Key); err != nil {
			return err
		}
		if err = requireAvailable(ctx, tx, o.LogicalID, p.Target); err != nil {
			return err
		}
		if p.RequireUnused {
			state, err := candidateState(ctx, tx, o.LogicalID, p.Target)
			if err != nil {
				return err
			}
			if state != "never_permitted" || p.TargetStart.Cursor != "" {
				return ErrConflict
			}
		}
		if err = checkTargetAnchor(ctx, tx, o.LogicalID, p.Target, p.TargetStart); err != nil {
			return err
		}
		m, err := encodeMapping(p, "", "")
		if err != nil {
			return err
		}
		included, err := json.Marshal(p.Included)
		if err != nil {
			return err
		}
		omitted, err := json.Marshal(p.Omitted)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO transfers(transfer_id,logical_id,operation_id,target_native,seq_start,seq_end,source_version,included_ranges,omitted_ranges,method,budget,digest,native_receipt,dedup_map,result) VALUES(?,?,?,?,0,?,?,?,?,'prefix',?,?,'',?,'attempting')`, o.ID, o.LogicalID, o.ID, keyID(p.Target), p.SourceEnd, p.SourceTail.Fingerprint, string(included), string(omitted), p.Budget, p.PrefixMAC[:], string(m))
		if err != nil {
			return err
		}
		return updateOne(tx.ExecContext(ctx, `UPDATE operations SET stage='send_attempting',source_native=?,target_native=?,updated=? WHERE operation_id=? AND stage=?`, keyID(g.Key), keyID(p.Target), time.Now().UnixMilli(), o.ID, o.State))
	})
}

const transferSelect = `SELECT t.operation_id,n.driver,n.namespace,n.native_id,n.discriminator,t.seq_end,t.included_ranges,t.omitted_ranges,t.budget,t.digest,t.dedup_map,t.result,t.native_receipt FROM transfers t JOIN native_sessions n ON n.logical_id=t.logical_id AND n.native_key=t.target_native`

func scanTransfer(r row) (t Transfer, err error) {
	var inc, omit, encoded string
	var digest []byte
	err = r.Scan(&t.OperationID, &t.Target.Kind, &t.Target.Namespace, &t.Target.ID, &t.Target.Discriminator, &t.SourceEnd, &inc, &omit, &t.Budget, &digest, &encoded, &t.State, &t.Receipt)
	if err != nil {
		return
	}
	var m mapping
	if err = json.Unmarshal([]byte(encoded), &m); err != nil {
		return
	}
	if err = json.Unmarshal([]byte(inc), &t.Included); err != nil {
		return
	}
	if err = json.Unmarshal([]byte(omit), &t.Omitted); err != nil {
		return
	}
	if len(digest) != 32 {
		return Transfer{}, ErrConflict
	}
	copy(t.PrefixMAC[:], digest)
	t.Source, t.SourceTail, t.TargetStart, t.PrefixBytes, t.InputMAC, t.MessageID, t.TargetSegment = m.Source, m.SourceTail, m.TargetStart, m.PrefixBytes, m.InputMAC, m.MessageID, m.TargetSegment
	return
}
func loadTransfer(ctx context.Context, q reader, id string) (Transfer, error) {
	return scanTransfer(q.QueryRowContext(ctx, transferSelect+` WHERE t.transfer_id=?`, id))
}
func (s *Store) Transfers(ctx context.Context, id string) ([]Transfer, error) {
	rows, err := s.db.QueryContext(ctx, transferSelect+` WHERE t.logical_id=? ORDER BY t.rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Transfer{}
	for rows.Next() {
		t, err := scanTransfer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// HandleTransfer settles a correlated Pi no-turn ACK without moving a segment
// boundary or crediting the target. It grants no further dispatch permission.
func (s *Store) HandleTransfer(ctx context.Context, id string, target driver.NativeKey, ack string) error {
	return s.endPiTransfer(ctx, id, target, ack, "", false)
}

// EndEmptyPiTransfer records the negative/no-turn disposition and retires
// the authenticated, never-materialized creation lease in one transaction.
// A blank ack here denotes a proven negative, never a timeout or lost reply.
func (s *Store) EndEmptyPiTransfer(ctx context.Context, id string, target driver.NativeKey, ack, reason string) error {
	return s.endPiTransfer(ctx, id, target, ack, reason, true)
}
func (s *Store) endPiTransfer(ctx context.Context, id string, target driver.NativeKey, ack, reason string, retire bool) error {
	if target.Kind != "pi" || !machineCode(ack, 1024) || !machineCode(reason, 128) || ack == "" && (!retire || reason == "") || ack != "" && reason != "" {
		return ErrConflict
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		o, _, err := readOperation(ctx, tx, id)
		if err != nil {
			return err
		}
		if o.State != "send_attempting" {
			return ErrConflict
		}
		result, stage := "handled", "completed"
		if ack == "" {
			result, stage = "failed", "failed"
		}
		if err := updateOne(tx.ExecContext(ctx, "UPDATE transfers SET result=?,native_receipt=? WHERE transfer_id=? AND target_native=? AND result='attempting'", result, ack, id, keyID(target))); err != nil {
			return err
		}
		if retire {
			if err := retireEmptyPiCandidate(ctx, tx, o.LogicalID, target); err != nil {
				return err
			}
		}
		return saveOp(ctx, tx, o, stage, ack, reason)
	})
}

// CommitHandoff consumes unique native acceptance evidence, not an idle event
// or matching text. msg may be empty until a receipt-correlated readback. The
// ACK does not itself advance the target tail or authorize prefix stripping.
func (s *Store) CommitHandoff(ctx context.Context, id string, target driver.NativeKey, receipt, msg string) error {
	if receipt == "" || !machineCode(receipt, 1024) || !machineCode(msg, 1024) {
		return ErrConflict
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		t, err := loadTransfer(ctx, tx, id)
		if err != nil {
			return err
		}
		if target != t.Target {
			return ErrOwnership
		}
		o, _, err := readOperation(ctx, tx, id)
		if err != nil {
			return err
		}
		if !(t.State == "attempting" && o.State == "send_attempting" || t.State == "unknown" && o.State == "unknown") {
			return ErrConflict
		}
		g, err := currentSegment(ctx, tx, o.LogicalID)
		if err != nil {
			return err
		}
		if g != t.Source {
			return ErrConflict
		}
		// A later scanner outage does not revoke an authenticated acceptance.
		// The transfer FK still pins ownership and the target anchor is immutable.
		if err = checkTargetAnchor(ctx, tx, o.LogicalID, target, t.TargetStart); err != nil {
			return err
		}
		if err = writeCheckpoint(ctx, tx, g, t.SourceTail, t.SourceEnd, "sealed"); err != nil {
			return err
		}
		seg := rand.Text()
		_, err = tx.ExecContext(ctx, `INSERT INTO segments(segment_id,logical_id,ordinal,native_key,branch,after_cursor,through_cursor,fingerprint,seq_start,seq_end,state) VALUES(?,?,?,?,?,?,?,?,?,?,'open')`, seg, o.LogicalID, g.Ordinal+1, keyID(target), t.TargetStart.Branch, t.TargetStart.Cursor, t.TargetStart.Cursor, t.TargetStart.Fingerprint, t.SourceEnd, t.SourceEnd)
		if err != nil {
			return err
		}
		if err = updateOne(tx.ExecContext(ctx, `UPDATE logical_sessions SET last_bound_native=? WHERE logical_id=?`, keyID(target), o.LogicalID)); err != nil {
			return err
		}
		m, err := encodeMapping(t.TransferPlan, msg, seg)
		if err != nil {
			return err
		}
		if err = updateOne(tx.ExecContext(ctx, `UPDATE transfers SET result='accepted',native_receipt=?,dedup_map=? WHERE transfer_id=?`, receipt, string(m), id)); err != nil {
			return err
		}
		reason := ""
		if o.State == "unknown" {
			reason = "terminal_unknown"
		}
		return saveOp(ctx, tx, o, "accepted", receipt, reason)
	})
}

// Verification describes a read-back record uniquely correlated by the adapter
// to Receipt, not matched by message contents. Start is the read-back anchor
// immediately preceding this user input (not an arbitrary paging cursor). No native I/O occurs inside a catalog transaction.
type Verification struct {
	Target              driver.NativeKey
	Start               Boundary
	Receipt, MessageID  string
	PrefixBytes         int
	PrefixMAC, InputMAC [32]byte
}

func (s *Store) VerifyTransfer(ctx context.Context, id string, v Verification) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		t, err := loadTransfer(ctx, tx, id)
		if err != nil {
			return err
		}
		if t.State != "accepted" && t.State != "verified" || v.Target != t.Target || v.Start != t.TargetStart || v.Receipt != t.Receipt || v.MessageID == "" || v.MessageID == v.Start.Cursor || !machineCode(v.MessageID, 1024) || t.MessageID != "" && v.MessageID != t.MessageID || v.PrefixBytes != t.PrefixBytes || !hmac.Equal(v.PrefixMAC[:], t.PrefixMAC[:]) || !hmac.Equal(v.InputMAC[:], t.InputMAC[:]) {
			return ErrConflict
		}
		if t.State == "verified" {
			return nil
		}
		m, err := encodeMapping(t.TransferPlan, v.MessageID, t.TargetSegment)
		if err != nil {
			return err
		}
		return updateOne(tx.ExecContext(ctx, `UPDATE transfers SET result='verified',dedup_map=? WHERE transfer_id=? AND result='accepted'`, string(m), id))
	})
}

// provenUnsent must come from binding evidence, never from timeout or EOF.
func (s *Store) FailTransfer(ctx context.Context, id string, provenUnsent bool, reason string) error {
	if !machineCode(reason, 128) {
		return ErrConflict
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		t, err := loadTransfer(ctx, tx, id)
		if err != nil {
			return err
		}
		o, _, err := readOperation(ctx, tx, id)
		if err != nil {
			return err
		}
		// Exit notification and the failed RPC can independently report the
		// same uncertain send. Preserve its first reason and fence, and let
		// both callers observe the recorded outcome (never a send permit).
		if !provenUnsent && t.State == "unknown" && o.State == "unknown" {
			return nil
		}
		if !(t.State == "attempting" && o.State == "send_attempting" || provenUnsent && t.State == "unknown" && o.State == "unknown") {
			return ErrConflict
		}
		to := "unknown"
		if provenUnsent {
			to = "failed"
		}
		if err = updateOne(tx.ExecContext(ctx, `UPDATE transfers SET result=? WHERE transfer_id=?`, to, id)); err != nil {
			return err
		}
		return saveOp(ctx, tx, o, to, "", reason)
	})
}
