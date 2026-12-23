package pirpc

import (
	"context"
	"encoding/json"
	"errors"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
)

// IdentityError means Pi reports a different session than the one whose writer
// lock this handle holds. It is never treated like an ordinary refresh error.
type IdentityError struct{ reason string }

func (e *IdentityError) Error() string { return "unexpected Pi session identity: " + e.reason }

type snapshotCaller interface {
	Call(context.Context, map[string]any) (json.RawMessage, error)
}

// QuerySnapshot runs outside the actor. expectID is the native id the handle
// is bound to; empty accepts the id of a session Pi has just created.
// Only display snapshots may omit history after an oversized get_entries.
// Proofs, forks and handoffs still call Entries directly and require its data.
func QuerySnapshot(ctx context.Context, c snapshotCaller, file, expectID string, prep session.SnapshotPreparation, metadataOnly bool) (*session.PreparedSnapshot, error) {
	st, err := State(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := checkIdentity(st, file, expectID); err != nil {
		return nil, err
	}
	var en json.RawMessage
	if !metadataOnly {
		en, err = Entries(ctx, c)
		switch {
		case errors.Is(err, rpc.ErrFrameTooLarge):
			en = nil
		case err != nil:
			return nil, err
		case len(en) == 0:
			return nil, errors.New("missing Pi get_entries data")
		}
	}
	stats, err := Stats(ctx, c)
	if err != nil {
		return nil, err
	}
	if len(stats) == 0 || string(stats) == "null" {
		return nil, errors.New("missing Pi get_session_stats data")
	}
	return prep.Prepare(st, en, stats)
}

type uniqueField[T any] struct {
	value T
	set   bool
}

func (v *uniqueField[T]) UnmarshalJSON(raw []byte) error {
	if v.set {
		return &IdentityError{"ambiguous session identity"}
	}
	v.set = true
	return json.Unmarshal(raw, &v.value)
}

func checkIdentity(st json.RawMessage, file, expectID string) error {
	var check struct {
		SessionID, SessionFile, Cwd uniqueField[string]
	}
	if err := json.Unmarshal(st, &check); err != nil {
		var idErr *IdentityError
		if errors.As(err, &idErr) {
			return idErr
		}
		return &IdentityError{"missing session id"}
	}
	if check.SessionID.value == "" {
		return &IdentityError{"missing session id"}
	}
	if check.SessionFile.value != file {
		return &IdentityError{"Pi switched to another session file"}
	}
	if expectID != "" && check.SessionID.value != expectID {
		return &IdentityError{"session id changed"}
	}
	return nil
}

func State(ctx context.Context, c snapshotCaller) (json.RawMessage, error) {
	return c.Call(ctx, map[string]any{"type": "get_state"})
}
func Entries(ctx context.Context, c snapshotCaller) (json.RawMessage, error) {
	return c.Call(ctx, map[string]any{"type": "get_entries"})
}
func Stats(ctx context.Context, c snapshotCaller) (json.RawMessage, error) {
	return c.Call(ctx, map[string]any{"type": "get_session_stats"})
}

func ApplyContextStats(s *session.Stats, raw json.RawMessage) bool {
	var usage struct {
		ContextUsage *struct {
			Tokens        *int
			Percent       *float64
			ContextWindow int
		}
	}
	// Absent usage is unknown, not zero; an explicit null token count is
	// Pi's own "unknown until the next response" and is kept as such.
	if json.Unmarshal(raw, &usage) == nil && usage.ContextUsage != nil {
		s.ContextTokens, s.ContextPercent = usage.ContextUsage.Tokens, usage.ContextUsage.Percent
		if usage.ContextUsage.ContextWindow > 0 {
			s.ContextWindow = usage.ContextUsage.ContextWindow
		}
		return true
	}
	return false
}
