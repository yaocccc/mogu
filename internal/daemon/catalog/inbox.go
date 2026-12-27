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
	InboxLost                     // observed writer loss before acceptance
)

// Only observed causes belong in the marker, never backend diagnostics.
// Older error markers do not distinguish these cases.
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
}

func (v *InboxMarker) setResult(kind, cause string) {
	v.Kind, v.Cause = kind, cause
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

func (tx *writeTx) inboxTransition(o Operation, to, reason string, disposition InboxDisposition) {
	if tx.err != nil || disposition == InboxHandled {
		return
	}
	lost := to == "unknown" && reason == "writer_closed" && disposition == InboxLost
	start := to == "accepted" && o.State != "accepted" && (o.Intent == "next" || disposition == InboxRequest)
	if !start && !lost && to != "completed" && to != "failed" {
		return
	}
	v, err := marker(tx.ctx, tx.raw, o.LogicalID)
	if err != nil {
		tx.err = err
		return
	}
	if start || lost {
		// Independent request replies may be committed in either order.
		// Compare registration order, not receipt time or millisecond clocks.
		if v.Operation != "" {
			var newer bool
			tx.err = tx.raw.QueryRowContext(tx.ctx, `SELECT n.rowid > old.rowid FROM operations n, operations old
				WHERE n.operation_id=? AND old.operation_id=?`, o.ID, v.Operation).Scan(&newer)
			if tx.err != nil || !newer {
				return
			}
		}
		v = InboxMarker{Operation: o.ID}
		if lost {
			v.setResult("error", InboxWriterExit)
		}
		tx.putMarker(o.LogicalID, v)
		return
	}
	if v.Operation != o.ID {
		return
	}
	switch {
	case to == "completed":
		v.setResult("unread", "")
	case reason == "turn_failed":
		v.setResult("error", InboxTurnFailed)
	default:
		// Interrupted is also the recovery verdict after a crash that
		// produced no terminal message. Don't erase an observed writer loss.
		if v.Kind == "error" {
			return
		}
		v.setResult("", "")
	}
	tx.putMarker(o.LogicalID, v)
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

func (s *Store) Inbox(ctx context.Context, id string) ([]InboxResult, error) {
	query := `SELECT m.value,s.logical_id,s.name,s.raw_cwd,s.project_cwd,s.instance
		FROM meta m JOIN sessions s ON s.logical_id=substr(m.key,7)
		WHERE m.key GLOB 'inbox:*' AND s.state='visible' AND NOT s.hidden AND s.availability!='deleted'`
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
		var r InboxResult
		var data []byte
		if err := rows.Scan(&data, &r.ID, &r.Title, &r.Cwd, &r.ProjectCwd, &r.Instance); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &r.InboxMarker); err != nil {
			return nil, err
		}
		if r.Kind == "unread" || r.Kind == "error" {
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
			return ErrConflict
		}
		if v.Kind != "" {
			return nil
		}
		v.setResult("error", InboxWriterExit)
		tx.putMarker(id, v)
		return tx.err
	})
}

func (s *Store) MarkInbox(ctx context.Context, id, version string, read bool) (InboxMarker, error) {
	var v InboxMarker
	err := s.write(ctx, func(tx *writeTx) error {
		var err error
		v, err = marker(ctx, tx.raw, id)
		if err != nil {
			return err
		}
		if v.Version != version || version == "" || v.Kind == "" {
			return ErrConflict
		}
		tx.require(true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM sessions WHERE logical_id=? AND NOT hidden AND availability!='deleted')`, id)
		if v.Read != read {
			v.Read, v.Version = read, rand.Text()
			tx.putMarker(id, v)
		}
		return tx.err
	})
	return committedValue(v, err)
}
