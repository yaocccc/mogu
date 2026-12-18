package catalog

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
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
	SourceTail, TargetStart Boundary // preflight read-back by the selected writer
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
	// A merge walk catches unsorted input as well as overlap within or
	// across the two sets, without sorting or mutating either slice.
	var last uint64
	for len(a) > 0 || len(b) > 0 {
		if len(a) == 0 || len(b) > 0 && b[0].First < a[0].First {
			a, b = b, a
		}
		r := a[0]
		if r.First <= last || r.Last < r.First || r.Last > end {
			return false
		}
		last = r.Last
		a = a[1:]
	}
	return true
}
func transferBlocked(ctx context.Context, q reader, id string) error {
	return checkPredicate(ctx, q, false, ErrUnresolved, `SELECT EXISTS(SELECT 1 FROM transfers WHERE logical_id=? AND result IN ('attempting','unknown','accepted'))`, id)
}
func (tx *writeTx) saveOp(o Operation, to, receipt, reason string) error {
	tx.update(`UPDATE operations SET stage=?,native_receipt=?,error_category=?,updated=? WHERE operation_id=? AND stage=?`, to, receipt, reason, time.Now().UnixMilli(), o.ID, o.State)
	return tx.err
}

// Only the bounded, body-free transfer formats may reach the ledger.
func transferJSON[T mapping | []SeqRange](tx *writeTx, v T) string {
	if tx.err != nil {
		return ""
	}
	b, err := json.Marshal(v)
	tx.err = err
	return string(b)
}
func (tx *writeTx) mapping(p TransferPlan, msg, seg string) string {
	return transferJSON(tx, mapping{p.Source, p.SourceTail, p.TargetStart, p.PrefixBytes, p.InputMAC, msg, seg})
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
	return s.write(ctx, func(tx *writeTx) error {
		o := tx.operation(p.OperationID)
		if o.Kind != "submit" || o.Intent != "next" || o.LogicalID != p.Source.LogicalID || (o.State != "registered" && o.State != "queued") {
			return ErrConflict
		}
		tx.requireResolved(o.LogicalID)
		tx.require(false, ErrUnresolved, `SELECT EXISTS(SELECT 1 FROM operations WHERE logical_id=? AND kind IN `+submitKinds+` AND stage IN ('send_attempting','accepted'))`, o.LogicalID)
		g := p.Source
		tx.requireCurrent(o.LogicalID, g)
		tx.requireAvailable(o.LogicalID, g.Key)
		tx.requireAvailable(o.LogicalID, p.Target)
		if p.RequireUnused {
			state := readOne(tx, scalar[string], candidateSQL, o.LogicalID, keyID(p.Target))
			if state != "never_permitted" || p.TargetStart.Cursor != "" {
				return ErrConflict
			}
		}
		tx.requireTargetAnchor(o.LogicalID, p.Target, p.TargetStart)
		m := tx.mapping(p, "", "")
		included, omitted := transferJSON(tx, p.Included), transferJSON(tx, p.Omitted)
		tx.exec(`INSERT INTO transfers(transfer_id,logical_id,operation_id,target_native,seq_start,seq_end,source_version,included_ranges,omitted_ranges,method,budget,digest,native_receipt,dedup_map,result) VALUES(?,?,?,?,0,?,?,?,?,'prefix',?,?,'',?,'attempting')`, o.ID, o.LogicalID, o.ID, keyID(p.Target), p.SourceEnd, p.SourceTail.Fingerprint, included, omitted, p.Budget, p.PrefixMAC[:], m)
		tx.update(`UPDATE operations SET stage='send_attempting',source_native=?,target_native=?,updated=? WHERE operation_id=? AND stage=?`, keyID(g.Key), keyID(p.Target), time.Now().UnixMilli(), o.ID, o.State)
		return tx.err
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
func (tx *writeTx) transfer(id string) Transfer {
	return readOne(tx, scanTransfer, transferSelect+` WHERE t.transfer_id=?`, id)
}
func (s *Store) Transfers(ctx context.Context, id string) ([]Transfer, error) {
	return collect(ctx, s.rd, []Transfer{}, scanTransfer, transferSelect+` WHERE t.logical_id=? ORDER BY t.rowid`, id)
}

// HandleTransfer settles a correlated Pi no-turn ACK without moving a segment
// boundary or crediting the target. It grants no further dispatch permission.
func (s *Store) HandleTransfer(ctx context.Context, id string, target driver.NativeKey, ack string) error {
	return s.endPiTransfer(ctx, id, target, ack, "", false)
}

// EndEmptyPiTransfer records the negative/no-turn disposition and retires
// the authenticated, never-materialized creation receipt in one transaction.
// A blank ack here denotes a proven negative, never a timeout or lost reply.
func (s *Store) EndEmptyPiTransfer(ctx context.Context, id string, target driver.NativeKey, ack, reason string) error {
	return s.endPiTransfer(ctx, id, target, ack, reason, true)
}
func (s *Store) endPiTransfer(ctx context.Context, id string, target driver.NativeKey, ack, reason string, retire bool) error {
	if target.Kind != "pi" || !machineCode(ack, 1024) || !machineCode(reason, 128) || ack == "" && (!retire || reason == "") || ack != "" && reason != "" {
		return ErrConflict
	}
	return s.write(ctx, func(tx *writeTx) error {
		o := tx.operation(id)
		if o.State != "send_attempting" {
			return ErrConflict
		}
		result, stage := "handled", "completed"
		if ack == "" {
			result, stage = "failed", "failed"
		}
		tx.update("UPDATE transfers SET result=?,native_receipt=? WHERE transfer_id=? AND target_native=? AND result='attempting'", result, ack, id, keyID(target))
		if retire {
			tx.retireEmptyPiCandidate(o.LogicalID, target)
		}
		return tx.saveOp(o, stage, ack, reason)
	})
}

// CommitHandoff consumes unique native acceptance evidence, not an idle event
// or matching text. msg may be empty until a receipt-correlated readback. The
// ACK does not itself advance the target tail or authorize prefix stripping.
func (s *Store) CommitHandoff(ctx context.Context, id string, target driver.NativeKey, receipt, msg string) error {
	if receipt == "" || !machineCode(receipt, 1024) || !machineCode(msg, 1024) {
		return ErrConflict
	}
	return s.write(ctx, func(tx *writeTx) error {
		t := tx.transfer(id)
		if target != t.Target {
			return ErrOwnership
		}
		o := tx.operation(id)
		if !(t.State == "attempting" && o.State == "send_attempting" || t.State == "unknown" && o.State == "unknown") {
			return ErrConflict
		}
		g := t.Source
		tx.requireCurrent(o.LogicalID, g)
		// A later scanner outage does not revoke an authenticated acceptance.
		// The transfer FK still pins ownership and the target anchor is immutable.
		tx.requireTargetAnchor(o.LogicalID, target, t.TargetStart)
		if err := tx.writeCheckpoint(g, t.SourceTail, t.SourceEnd, "sealed"); err != nil {
			return err
		}
		seg := rand.Text()
		tx.exec(`INSERT INTO segments(segment_id,logical_id,ordinal,native_key,branch,after_cursor,through_cursor,fingerprint,seq_start,seq_end,state) VALUES(?,?,?,?,?,?,?,?,?,?,'open')`, seg, o.LogicalID, g.Ordinal+1, keyID(target), t.TargetStart.Branch, t.TargetStart.Cursor, t.TargetStart.Cursor, t.TargetStart.Fingerprint, t.SourceEnd, t.SourceEnd)
		tx.update(`UPDATE logical_sessions SET last_bound_native=? WHERE logical_id=?`, keyID(target), o.LogicalID)
		m := tx.mapping(t.TransferPlan, msg, seg)
		tx.update(`UPDATE transfers SET result='accepted',native_receipt=?,dedup_map=? WHERE transfer_id=?`, receipt, m, id)
		reason := ""
		if o.State == "unknown" {
			reason = "terminal_unknown"
		}
		return tx.saveOp(o, "accepted", receipt, reason)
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
	return s.write(ctx, func(tx *writeTx) error {
		t := tx.transfer(id)
		if t.State != "accepted" && t.State != "verified" || v.Target != t.Target || v.Start != t.TargetStart || v.Receipt != t.Receipt || v.MessageID == "" || v.MessageID == v.Start.Cursor || !machineCode(v.MessageID, 1024) || t.MessageID != "" && v.MessageID != t.MessageID || v.PrefixBytes != t.PrefixBytes || !hmac.Equal(v.PrefixMAC[:], t.PrefixMAC[:]) || !hmac.Equal(v.InputMAC[:], t.InputMAC[:]) {
			return ErrConflict
		}
		if t.State == "verified" {
			return nil
		}
		m := tx.mapping(t.TransferPlan, v.MessageID, t.TargetSegment)
		tx.update(`UPDATE transfers SET result='verified',dedup_map=? WHERE transfer_id=? AND result='accepted'`, m, id)
		return tx.err
	})
}

// provenUnsent must come from binding evidence, never from timeout or EOF.
func (s *Store) FailTransfer(ctx context.Context, id string, provenUnsent bool, reason string) error {
	if !machineCode(reason, 128) {
		return ErrConflict
	}
	return s.write(ctx, func(tx *writeTx) error {
		t := tx.transfer(id)
		o := tx.operation(id)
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
		tx.update(`UPDATE transfers SET result=? WHERE transfer_id=?`, to, id)
		return tx.saveOp(o, to, "", reason)
	})
}
