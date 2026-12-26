//go:build unix

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiPreflightEntriesValidation(t *testing.T) {
	f := setup(t)
	f.d.cfg.FileAliases = true
	bin := filepath.Join(f.root, "preflight-peer")
	const peer = `#!/usr/bin/env python3
import json, os, pathlib, sys
root = pathlib.Path(os.environ['MOGU_TEST_DIR'])
path = sys.argv[sys.argv.index('--session') + 1]
assert pathlib.Path(path).is_relative_to(root)
models = [dict(provider='p', id='m1', input=['text'])]
level = 'low'
for line in sys.stdin:
    q = json.loads(line)
    t = q['type']
    with (root / 'log').open('a') as out:
        out.write(line)
    d = {}
    if t == 'get_state':
        d = dict(sessionFile=path, sessionId='seed-id', model=models[0], thinkingLevel=level,
                 isStreaming=False, isCompacting=False, pendingMessageCount=0)
    elif t == 'get_available_models':
        d = {'models': models}
    elif t == 'get_available_thinking_levels':
        d = {'levels': ['low', 'high']}
    elif t == 'set_thinking_level':
        level = q['level']
    elif t == 'get_entries':
        mode = (root / 'entries-mode').read_text().strip() if (root / 'entries-mode').exists() else 'valid-empty'
        if mode == 'header-mismatch':
            d = {'entries': [{'type': 'session', 'id': 'other-session-id'}]}
        elif mode == 'missing':
            d = {}
        elif mode == 'null':
            d = {'entries': None}
        elif mode == 'valid-empty':
            d = {'entries': []}
        elif mode == 'valid-header':
            d = {'entries': [{'type': 'session', 'id': 'seed-id'}]}
    elif t == 'prompt':
        d = {'disposition': 'started'}
    print(json.dumps(dict(type='response', command=t, id=q['id'], success=True, data=d)), flush=True)
`
	require.NoError(t, os.WriteFile(bin, []byte(peer), 0o700))
	f.d.cfg.Bin = bin

	rawB := f.resume(t, t.Context())
	defer rawB.Close()
	b := rawB.(*binding)

	loggedPrompts := func() int {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(f.root, "log"))
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		require.NoError(t, err)
		count := 0
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if line == "" {
				continue
			}
			var cmd struct{ Type string }
			require.NoError(t, json.Unmarshal([]byte(line), &cmd))
			if cmd.Type == "prompt" {
				count++
			}
		}
		return count
	}
	setMode := func(mode string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(f.root, "entries-mode"), []byte(mode), 0o600))
	}

	// Invalid get_entries responses must fail CheckNext and routed Send without
	// writing a prompt or leaving unexpected side effects.
	for _, tc := range []struct {
		name string
		mode string
	}{
		{"header_mismatch", "header-mismatch"},
		{"missing_entries", "missing"},
		{"null_entries", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setMode(tc.mode)
			beforePrompts := loggedPrompts()

			err := b.CheckNext(t.Context())
			require.Thatf(t, err != nil, "%s: CheckNext unexpectedly passed", tc.name)
			require.Thatf(t, loggedPrompts() == beforePrompts, "%s: CheckNext wrote prompt", tc.name)

			// Exercise prepareRoute's nextState path as well (changed thinking + ConfirmSettings).
			confirmed := false
			rec, err := b.Send(t.Context(), driver.Input{
				OperationID: "reject-" + tc.name,
				Text:        "must not send",
				Provider:    "p",
				Model:       "m1",
				Thinking:    "high",
				ConfirmSettings: func(context.Context, string) error {
					confirmed = true
					return nil
				},
			})
			require.Thatf(t, rec.State == driver.NotWritten && errors.Is(err, driver.ErrSettingsUnconfirmed),
				"%s: Send got receipt=%+v err=%v", tc.name, rec, err)
			require.Thatf(t, !confirmed, "%s: ConfirmSettings called despite invalid entries", tc.name)
			require.Thatf(t, loggedPrompts() == beforePrompts, "%s: rejected Send wrote prompt", tc.name)

			// Reset thinking back to low for subsequent cases via valid empty entries.
			setMode("valid-empty")
			rec, err = b.Send(t.Context(), driver.Input{
				OperationID: "reset-" + tc.name,
				Text:        "reset",
				Provider:    "p",
				Model:       "m1",
				Thinking:    "low",
				ConfirmSettings: func(context.Context, string) error {
					return nil
				},
			})
			require.Thatf(t, err == nil && rec.State == driver.Accepted, "%s reset: %+v, %v", tc.name, rec, err)
		})
	}

	// Valid empty entries array must pass CheckNext and allow prompt dispatch.
	t.Run("valid_empty_entries", func(t *testing.T) {
		setMode("valid-empty")
		beforePrompts := loggedPrompts()
		require.NoError(t, b.CheckNext(t.Context()))
		rec, err := b.Send(t.Context(), driver.Input{
			OperationID: "ok-empty",
			Text:        "hello empty",
			Provider:    "p",
			Model:       "m1",
			Thinking:    "high",
			ConfirmSettings: func(context.Context, string) error {
				return nil
			},
		})
		require.Thatf(t, err == nil && rec.State == driver.Accepted, "got %+v, %v", rec, err)
		require.Thatf(t, loggedPrompts() == beforePrompts+1, "expected 1 prompt write")
	})

	// Oversized get_entries frame must fall back to metadata-only verification.
	t.Run("oversized_frame_fallback", func(t *testing.T) {
		beforePrompts := loggedPrompts()
		calls := 0
		st, err := b.nextStateWith(t.Context(), func(context.Context) (json.RawMessage, error) {
			calls++
			return nil, rpc.ErrFrameTooLarge
		})
		require.NoError(t, err)
		require.Thatf(t, calls == 1 && st.Model.value.ID.value == "m1", "calls=%d state=%+v", calls, st)
		require.Thatf(t, loggedPrompts() == beforePrompts, "oversized preflight wrote prompt")
	})
}
