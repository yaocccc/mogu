//go:build unix

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPreviewCommandsStartup(t *testing.T) {
	for _, mode := range []string{"burst", "interactive", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			t.Setenv("MOGU_TEST_PI_PREVIEW", mode)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			got, err := f.d.PreviewCommands(ctx, f.cwd)
			if mode == "burst" {
				require.NoError(t, err)
				require.That(t, len(got) == 1 && got[0].Name == "fixture-command", got)
			} else {
				require.That(t, errors.Is(err, driver.ErrUnavailable) && len(got) == 0, err, got)
				require.That(t, (ctx.Err() != nil) == (mode == "timeout"), ctx.Err())
			}
			data, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
			require.NoError(t, err)
			require.That(t, strings.Contains(string(data), `"kind": "exit"`) && !strings.Contains(string(data), "extension_ui_response"), string(data))
		})
	}
}

func ownerActions(t *testing.T, b driver.Binding) (driver.CommandSource, driver.Compactor) {
	t.Helper()
	s, lists := b.(driver.CommandSource)
	c, compacts := b.(driver.Compactor)
	require.Thatf(t, lists && compacts, "live Pi binding: CommandSource=%t Compactor=%t", lists, compacts)
	return s, c
}

func TestPiOwnerActionsNative(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	s, c := ownerActions(t, b)
	rows, err := s.Commands(ctx)
	require.That(t, err == nil && len(rows) == 1 && rows[0].Name == "fixture-command" && rows[0].Source == "extension", rows, err)
	const instructions = "  keep 引用\n\tand trailing spaces  "
	require.NoError(t, c.CompactWritten(ctx, "", nil))
	require.NoError(t, c.CompactWritten(ctx, instructions, nil))

	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	starts := 0
	var calls []string
	for line := range strings.Lines(string(raw)) {
		var row struct {
			Kind    string
			Command map[string]any
		}
		require.NoError(t, json.Unmarshal([]byte(line), &row))
		if row.Kind == "start" {
			starts++
		}
		switch row.Command["type"] {
		case "get_commands", "compact":
			delete(row.Command, "id")
			data, err := json.Marshal(row.Command)
			require.NoError(t, err)
			calls = append(calls, string(data))
		case "prompt":
			t.Fatal("action sent as prompt")
		}
	}
	require.That(t, starts == 1 && slices.Equal(calls, []string{
		`{"type":"get_commands"}`, `{"type":"compact"}`,
		`{"customInstructions":"  keep 引用\n\tand trailing spaces  ","type":"compact"}`,
	}), starts, calls)
}

// As in receiptPeer, hold the reply (not the reader) until abort. The mode
// file also supplies native catalogs and correlated reply faults not exposed
// by the ordinary fake_rpc.py peer.
func actionPeer(t *testing.T, f *fixture) {
	t.Helper()
	const peer = `#!/usr/bin/env python3
import json, os, pathlib, sys
root = pathlib.Path(os.environ['MOGU_TEST_DIR'])
path = sys.argv[sys.argv.index('--session') + 1]
assert pathlib.Path(path).is_relative_to(root) and os.environ['HOME'] == str(root)
held = None
for line in sys.stdin:
    q = json.loads(line); typ = q['type']
    r = dict(type='response', id=q['id'], command=typ, success=True)
    if typ == 'get_state': r['data'] = dict(sessionFile=path, sessionId='seed-id')
    if typ in ('get_commands', 'compact', 'prompt', 'abort'):
        with (root/'actions').open('a') as out: print(typ, file=out)
        mode = (root/'mode').read_text()
        if mode == 'reject': r.update(success=False, error='private-native-diagnostic')
        elif mode == 'wrong': r.update(command='abort', success=False, error='private-native-diagnostic')
        elif typ == 'get_commands': r['data'] = json.loads(mode)
        elif typ == 'compact' and mode == 'hold': held = r; continue
        elif typ == 'abort' and held: print(json.dumps(held), flush=True); held = None
    print(json.dumps(r), flush=True)
`
	f.d.cfg.Bin = filepath.Join(f.root, "action-peer")
	require.NoError(t, os.WriteFile(f.d.cfg.Bin, []byte(peer), 0700))
}

func TestPiOwnerActionsCatalog(t *testing.T) {
	f := setup(t)
	actionPeer(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	s, _ := ownerActions(t, b)
	mode(t, f, `{"commands":[{"name":"skill:检查","source":"skill","description":"  Review / diff  ","path":"private"},{"name":"review","source":"prompt"}]}`)
	rows, err := s.Commands(ctx)
	require.That(t, err == nil && slices.Equal(rows, []driver.Command{
		{Name: "skill:检查", Source: "skill", Description: "  Review / diff  "}, {Name: "review", Source: "prompt"},
	}), rows, err)
	for _, bad := range []string{
		"reject", `{}`, `{"commands":null}`, `{"commands":{}}`, `{"commands":[null]}`,
		`{"commands":[{"name":"a","source":"extension"},{"source":"prompt"}]}`,
		`{"commands":[{"name":"a","source":"skill","description":false}]}`,
	} {
		mode(t, f, bad)
		rows, err := s.Commands(ctx)
		require.That(t, rows == nil && err == driver.ErrUnavailable, bad, rows, err)
	}
}

func TestPiOwnerActionsCompactReceipt(t *testing.T) {
	f := setup(t)
	actionPeer(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	_, c := ownerActions(t, b)
	for _, fault := range []string{"reject", "wrong"} {
		mode(t, f, fault)
		written := make(chan struct{})
		err := c.CompactWritten(ctx, "", written)
		require.That(t, err != nil && !strings.Contains(err.Error(), "private-native-diagnostic"), fault, err)
		require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) == (fault == "wrong"), fault, err)
		if fault == "reject" {
			require.That(t, err == driver.ErrUnavailable, err)
		}
		select {
		case <-written:
		default:
			t.Fatal("missing write signal")
		}
	}
	raw, err := os.ReadFile(filepath.Join(f.root, "actions"))
	require.That(t, err == nil && string(raw) == "compact\ncompact\n", string(raw), err)
}

func TestPiCompactBoundsNativeWait(t *testing.T) {
	f := setup(t)
	b := f.resume(t, t.Context()).(*binding)
	defer b.Close()
	// The daemon normally supplies its own lifetime, not a request timeout.
	// The same bounded context must cover the write and the ACK.
	var bounded bool
	b.verify = func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		bounded = ok && time.Until(deadline) > 0 && time.Until(deadline) <= 2*time.Minute
		return driver.ErrClosed
	}
	err := b.CompactWritten(context.WithoutCancel(t.Context()), "", nil)
	require.That(t, errors.Is(err, driver.ErrClosed) && bounded, "unbounded compaction", err)
}

func TestPiOwnerActionsCompactBarrier(t *testing.T) {
	f := setup(t)
	actionPeer(t, f)
	mode(t, f, "hold")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	_, c := ownerActions(t, b)
	live := b.(*binding)
	verify := live.verify
	pre, release := make(chan struct{}), make(chan struct{})
	first := true
	live.verify = func(ctx context.Context) error {
		if first {
			first = false
			close(pre)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return verify(ctx)
	}
	written, result := make(chan struct{}), make(chan error, 1)
	go func() { result <- c.CompactWritten(ctx, "", written) }()
	select {
	case <-pre:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-written:
		t.Fatal("compact signalled during preflight")
	default:
	}
	r, err := b.Send(ctx, driver.Input{OperationID: "busy", Text: "never"})
	require.That(t, r.State == driver.NotWritten && errors.Is(err, driver.ErrBusy), r, err)
	close(release)
	select {
	case <-written:
	case <-ctx.Done():
		t.Fatal("compact waited for ACK before allowing abort")
	}
	select {
	case err := <-result:
		t.Fatal("completed without ACK", err)
	default:
	}
	require.NoError(t, b.Stop(ctx))
	require.NoError(t, <-result)
	raw, err := os.ReadFile(filepath.Join(f.root, "actions"))
	require.That(t, err == nil && string(raw) == "compact\nabort\n", string(raw), err)
}

func TestPiOwnerActionsFences(t *testing.T) {
	for _, action := range []string{"get_commands", "compact"} {
		t.Run(action, func(t *testing.T) {
			f := setup(t)
			faultPeer(t, f)
			mode(t, f, "normal")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			b := f.resume(t, ctx)
			defer b.Close()
			s, c := ownerActions(t, b)
			call := func() error {
				if action == "get_commands" {
					rows, err := s.Commands(ctx)
					require.That(t, rows == nil, rows)
					return err
				}
				written := make(chan struct{})
				err := c.CompactWritten(ctx, "", written)
				select {
				case <-written:
				default:
					t.Fatal("stranded compact barrier")
				}
				return err
			}
			live := b.(*binding)
			f.d.active.Delete(f.k)
			require.That(t, errors.Is(call(), driver.ErrClosed), "detached writer admitted")
			f.d.active.Store(f.k, live)
			verify := live.verify
			live.verify = func(q context.Context) error {
				err := verify(q)
				mode(t, f, "wrong-id") // change after successful preflight
				return err
			}
			err := call()
			require.That(t, errors.Is(err, driver.ErrHistory) && errors.Is(err, driver.ErrDeliveryUnknown) == (action == "compact"), err)
			err = call()
			require.That(t, err == driver.ErrHistory, err)
			require.NoError(t, b.Close())
			require.That(t, errors.Is(call(), driver.ErrClosed))
			raw, err := os.ReadFile(filepath.Join(f.root, "fault-wire"))
			require.That(t, err == nil && strings.Count(string(raw), action+"\n") == 1, string(raw), err)
		})
	}
}
