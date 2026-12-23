package pirpc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/require"
)

type snapshotRPC func(string) (json.RawMessage, error)

func (f snapshotRPC) Call(_ context.Context, cmd map[string]any) (json.RawMessage, error) {
	return f(cmd["type"].(string))
}

func TestLargeFrameDisplaySnapshot(t *testing.T) {
	var calls []string
	var state session.State
	call := snapshotRPC(func(cmd string) (json.RawMessage, error) {
		calls = append(calls, cmd)
		switch cmd {
		case "get_state":
			return []byte(`{"sessionId":"s","sessionFile":"f","model":{"id":"m"},"thinkingLevel":"high"}`), nil
		case "get_session_stats":
			return []byte(`{"totalMessages":7}`), nil
		default:
			return nil, rpc.ErrFrameTooLarge
		}
	})
	for _, limited := range []bool{false, true} {
		calls = nil
		p, err := QuerySnapshot(t.Context(), call, "f", "s", state.SnapshotPreparation(), limited)
		require.Thatf(t, err == nil && !p.HasEntries(), "expected metadata only: %v", err)
		state.ApplySnapshot(p)
		want := []string{"get_state", "get_entries", "get_session_stats"}
		if limited {
			want = []string{"get_state", "get_session_stats"}
		}
		require.Thatf(t, slices.Equal(calls, want) && state.Model.ID == "m" && state.Thinking == "high" && state.Stats.TotalMessages == 7, "calls=%v model=%s thinking=%s stats=%+v", calls, state.Model.ID, state.Thinking, state.Stats)
	}
	_, err := Entries(t.Context(), call)
	require.Thatf(t, errors.Is(err, rpc.ErrFrameTooLarge), "authoritative history lost its error: %v", err)
	_, err = QuerySnapshot(t.Context(), call, "f", "other", state.SnapshotPreparation(), true)
	require.That(t, err != nil, "metadata-only refresh ignored identity drift")
}

func TestLargeFrameSnapshotRejectsOtherFailures(t *testing.T) {
	for _, tc := range []struct {
		command string
		data    string
		err     error
	}{
		{"get_entries", "", nil},
		{"get_entries", "{}", nil},
		{"get_entries", "", context.Canceled},
		{"get_state", "", rpc.ErrFrameTooLarge},
		{"get_session_stats", "", rpc.ErrFrameTooLarge},
		{"get_session_stats", "", nil},
	} {
		call := snapshotRPC(func(cmd string) (json.RawMessage, error) {
			if cmd == tc.command {
				return []byte(tc.data), tc.err
			}
			if cmd == "get_entries" {
				return nil, rpc.ErrFrameTooLarge
			}
			return []byte(`{"sessionId":"s","sessionFile":"f"}`), nil
		})
		_, err := QuerySnapshot(t.Context(), call, "f", "s", session.SnapshotPreparation{}, false)
		require.Thatf(t, err != nil && (tc.err == nil || errors.Is(err, tc.err)), "%+v: %v", tc, err)
	}
}

func TestSnapshotRejectsAmbiguousIdentity(t *testing.T) {
	for _, raw := range []string{
		`{"sessionId":"other","SessionID":"s","sessionFile":"f"}`,
		`{"sessionId":"other","sessionId":"s","sessionFile":"f"}`,
		`{"sessionId":"s","sessionFile":"other","SessionFile":"f"}`,
		`{"sessionId":"s","sessionFile":"other","sessionFile":"f"}`,
		`{"sessionId":"s","sessionFile":"f","cwd":"/a","Cwd":"/b"}`,
		`{"sessionId":"s","sessionFile":"f","cwd":"/a","cwd":"/b"}`,
	} {
		call := snapshotRPC(func(cmd string) (json.RawMessage, error) {
			if cmd == "get_state" {
				return []byte(raw), nil
			}
			if cmd == "get_session_stats" {
				return []byte(`{}`), nil
			}
			return []byte(`{"entries":[],"leafId":null}`), nil
		})
		_, err := QuerySnapshot(t.Context(), call, "f", "s", session.SnapshotPreparation{}, true)
		var idErr *IdentityError
		require.Thatf(t, errors.As(err, &idErr), "expected IdentityError for %s, got %v", raw, err)
	}
}
