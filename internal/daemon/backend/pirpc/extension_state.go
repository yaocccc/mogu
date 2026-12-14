package pirpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"unicode/utf8"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

// ExtensionState is a complete, opaque backend view. A null Data value
// removes the view but still advances its revision.
type ExtensionState struct {
	Key      string          `json:"key"`
	Revision uint64          `json:"revision"`
	Data     json.RawMessage `json:"data"`
}

type extensionCaller interface {
	CallExtension(context.Context, string, any) (json.RawMessage, error)
}

var extensionKey = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,63}$`)

// ReadExtensionState uses the optional Pi bridge outside the session actor.
// Neither malformed payloads nor untrusted bridge errors become diagnostics.
func ReadExtensionState(ctx context.Context, c extensionCaller, key string) (ExtensionState, error) {
	if !extensionKey.MatchString(key) {
		return ExtensionState{}, errors.New("invalid extension state key")
	}
	raw, err := c.CallExtension(ctx, "extension.state.get", map[string]string{"key": key})
	if err != nil {
		if ctx.Err() != nil {
			return ExtensionState{}, ctx.Err()
		}
		if errors.Is(err, rpc.ErrExtensionUnavailable) {
			return ExtensionState{}, rpc.ErrExtensionUnavailable
		}
		return ExtensionState{}, errors.New("extension state unavailable")
	}
	state, ok := decodeExtensionState(raw)
	if !ok || state.Key != key {
		return ExtensionState{}, errors.New("invalid extension state response")
	}
	return state, nil
}

// Apply the same bounds to initial reads and pushed replacements. Unmarshal
// copies RawMessage, so a small view never retains the source RPC frame.
func decodeExtensionState(raw json.RawMessage) (ExtensionState, bool) {
	const maxData = 16 << 10
	var state ExtensionState
	if len(raw) > maxData+1024 || !utf8.Valid(raw) || json.Unmarshal(raw, &state) != nil ||
		!extensionKey.MatchString(state.Key) || state.Revision == 0 || state.Revision > 1<<53-1 ||
		len(state.Data) == 0 || len(state.Data) > maxData {
		return ExtensionState{}, false
	}
	if bytes.Equal(state.Data, []byte("null")) {
		return state, true
	}
	if state.Data[0] != '{' {
		return ExtensionState{}, false
	}
	// Keep nesting bounded even for small payloads, without interpreting
	// field names or converting JSON numbers to float64.
	dec := json.NewDecoder(bytes.NewReader(state.Data))
	dec.UseNumber()
	depth := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return state, true
		}
		if err != nil {
			return ExtensionState{}, false
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > 32 {
				return ExtensionState{}, false
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}
