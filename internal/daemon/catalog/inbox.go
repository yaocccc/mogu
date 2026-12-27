package catalog

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// InboxDisposition qualifies a dispatch transaction only. It is neither
// persisted as operation data nor reflected in its delivery verdict.
type InboxDisposition uint8

const (
	InboxTurn    InboxDisposition = iota
	InboxHandled                  // housekeeping command, not a native turn
	InboxRequest                  // an independent terminal RPC, including overlapping steers
	InboxLost                     // observed writer loss, independent of delivery
)

// Only observed causes belong in the marker, never backend diagnostics.
const (
	InboxWriterExit = "writer_exit"
	InboxTurnFailed = "turn_failed"
)

// One small marker per logical session, never a transcript, prompt or reply.
// An accepted primary operation owns the slot even before it settles. Thus
// delayed reconciliation of an earlier operation cannot overwrite this one.
type InboxMarker struct {
	Operation string
	Version   string
	Kind      string
	Cause     string `json:",omitempty"`
	At        int64
	Read      bool
	Manual    bool `json:",omitempty"`
}

func (v InboxMarker) validResult() bool {
	return v.Operation != "" && v.Version != "" && v.At > 0 && (v.Kind == "unread" || v.Kind == "error")
}

func (v *InboxMarker) setResult(kind, cause string) {
	v.Kind, v.Cause, v.Manual = kind, cause, false
	v.Read, v.Version, v.At = false, rand.Text(), time.Now().UnixMilli()
}

const inboxKey = "inbox:"

func (tx *writeTx) putMarker(id string, v InboxMarker) {
	data, err := json.Marshal(v)
	if err != nil {
		tx.err = err
		return
	}
	tx.exec("INSERT OR REPLACE INTO meta(key,value) VALUES(?,?)", inboxKey+id, data)
}

// Compare registration order, not receipt time or millisecond clocks.
// A late ACK for the same operation must preserve its exit and read bit.
func (tx *writeTx) claimInbox(v *InboxMarker, op string) bool {
	if v.Operation == op {
		return false
	}
	if v.Operation != "" {
		var newer bool
		tx.err = tx.raw.QueryRowContext(tx.ctx, `SELECT n.rowid > old.rowid FROM operations n, operations old
			WHERE n.operation_id=? AND old.operation_id=?`, op, v.Operation).Scan(&newer)
		if tx.err != nil || !newer {
			return false
		}
	}
	*v = InboxMarker{Operation: op}
	return true
}

func (tx *writeTx) putInboxExit(id string, v InboxMarker) bool {
	if v.Kind != "" {
		return false
	}
	v.setResult("error", InboxWriterExit)
	tx.putMarker(id, v)
	return true
}

// Report whether the visible result may have changed. A new owner can
// replace a read or pending marker without invalidating the live list.
func (tx *writeTx) inboxTransition(o Operation, to, reason string, disposition InboxDisposition) bool {
	if tx.err != nil || disposition == InboxHandled {
		return false
	}
	lost := disposition == InboxLost && to == "unknown" && reason == "writer_closed"
	start := to == "accepted" && o.State != "accepted" && (o.Intent == "next" || disposition == InboxRequest)
	result := to == "completed" || to == "failed" && reason == "turn_failed"
	exit := disposition == InboxLost && o.State == "accepted" && to == "accepted" && reason == "terminal_unknown"
	if !start && !lost && !result && !exit {
		// In particular, interrupted after a crash is not failure evidence.
		return false
	}
	v, err := marker(tx.ctx, tx.raw, o.LogicalID)
	if err != nil {
		tx.err = err
		return false
	}
	before := v.Kind != "" && !v.Read
	if start || lost {
		if !tx.claimInbox(&v, o.ID) {
			return false
		}
	} else if v.Operation != o.ID {
		return false
	}
	switch {
	case to == "completed":
		v.setResult("unread", "")
	case to == "failed":
		v.setResult("error", InboxTurnFailed)
	case disposition == InboxLost:
		return tx.putInboxExit(o.LogicalID, v)
	}
	tx.putMarker(o.LogicalID, v)
	return before || result
}

func marker(ctx context.Context, q *sql.Tx, id string) (InboxMarker, error) {
	var data []byte
	var v InboxMarker
	err := q.QueryRowContext(ctx, "SELECT value FROM meta WHERE key=?", inboxKey+id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	err = json.Unmarshal(data, &v)
	return v, err
}

// InboxResult is materialized from metadata alone. A missing or hidden
// binding cannot be used to resurrect a task.
type InboxResult struct {
	InboxMarker
	ID, Title, Cwd, ProjectCwd, Instance string
}

const inboxQuery = `SELECT m.value,s.logical_id,s.name,s.raw_cwd,s.project_cwd,s.instance
	FROM meta m JOIN sessions s ON s.logical_id=substr(m.key,7)
	WHERE m.key GLOB 'inbox:*' AND s.state='visible' AND NOT s.hidden AND s.availability!='deleted'`

func scanInboxResult(src row) (InboxResult, error) {
	var r InboxResult
	var data []byte
	if err := src.Scan(&data, &r.ID, &r.Title, &r.Cwd, &r.ProjectCwd, &r.Instance); err != nil {
		return r, err
	}
	err := json.Unmarshal(data, &r.InboxMarker)
	return r, err
}

func (s *Store) Inbox(ctx context.Context, id string) ([]InboxResult, error) {
	query := inboxQuery
	var args []any
	if id != "" {
		query += " AND m.key=?"
		args = append(args, inboxKey+id)
	}
	rows, err := s.rd.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboxResult
	for rows.Next() {
		r, err := scanInboxResult(rows)
		if err != nil {
			return nil, err
		}
		if !r.Read && r.validResult() {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// InboxExit records an observed loss of the active writer without inventing
// a delivery verdict. Later proven terminal evidence may supersede the loss.
func (s *Store) InboxExit(ctx context.Context, id, op string) error {
	return s.write(ctx, func(tx *writeTx) error {
		v, err := marker(ctx, tx.raw, id)
		if err != nil {
			return err
		}
		if v.Operation != op {
			// EOF followed an unknown dispatch, so no ACK claimed the slot.
			// Apply the same registration-order guard as EOF before the receipt.
			o := tx.operation(op)
			if o.LogicalID != id || o.Intent != "next" || o.State != "unknown" || !tx.claimInbox(&v, op) {
				return ErrConflict
			}
		}
		tx.putInboxExit(id, v)
		return tx.err
	})
}

// A read retains the token for undo. Restoring consumes it so a delayed
// read from another client cannot dismiss the restored result.
func (s *Store) MarkInbox(ctx context.Context, id, version string, unread bool) (InboxResult, error) {
	var r InboxResult
	err := s.write(ctx, func(tx *writeTx) error {
		var err error
		r, err = scanInboxResult(tx.raw.QueryRowContext(ctx, inboxQuery+" AND m.key=?", inboxKey+id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if !r.validResult() || r.Version != version || r.Read != unread {
			return ErrConflict
		}
		r.Read, r.Manual = !unread, unread
		if unread {
			r.Version = rand.Text()
		}
		tx.putMarker(id, r.InboxMarker)
		return tx.err
	})
	return committedValue(r, err)
}
