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

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

// This native RPC peer can change its in-memory identity without touching
// the selected session inode. Its only injected lease fault is confined to
// setup's private home and is restored before a replacement is attempted.
func faultPeer(t *testing.T, f *fixture) {
	t.Helper()
	const script = `#!/usr/bin/env python3
import json, os, pathlib, sys
root = pathlib.Path(os.environ['MOGU_TEST_DIR'])
path = sys.argv[sys.argv.index('--session') + 1]
assert pathlib.Path(path).is_relative_to(root) and os.environ['HOME'] == str(root)
for line in sys.stdin:
    q = json.loads(line); typ = q['type']
    with (root/'fault-wire').open('a') as out: print(typ, file=out)
    mode = (root/'mode').read_text()
    if mode == 'block-cleanup':
        (root/'.config/mogu/locks/registry.lock').chmod(0o644)
    data = {'sessionFile':path if mode != 'wrong-path' else path+'.other', 'sessionId':'wrong' if mode in ('wrong-id', 'block-cleanup') else 'seed-id'}
    if typ == 'get_entries': data = json.loads((root/'live-tree').read_text())
    print(json.dumps({'type':'response','command':typ,'id':q['id'],'success':True,'data':data}),flush=True)
`
	bin := filepath.Join(f.root, "fault-peer")
	require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
	f.d.cfg.Bin = bin
}
func mode(t *testing.T, f *fixture, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "mode"), []byte(value), 0600))
}

func TestMultiBackendPiCleanupPendingReservesSlot(t *testing.T) {
	f := setup(t)
	faultPeer(t, f)
	mode(t, f, "block-cleanup")
	reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: f.d, Health: driver.Ready})
	require.NoError(t, err)
	var c execution.Controller
	req := driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1}
	s, err := c.Open(t.Context(), reg, "pi", req)
	if s == nil || !errors.Is(err, driver.ErrHistory) {
		t.Fatalf("lost pending cleanup: slot=%v err=%v", s != nil, err)
	}
	if _, ok := <-s.Events(); ok {
		t.Fatal("published an unauthenticated event")
	}
	r, err := s.Send(t.Context(), driver.Input{OperationID: "bad", Text: "never"})
	require.That(t, r.State == driver.NotWritten && errors.Is(err, driver.ErrClosed), r, err)
	req.Epoch++
	if b, err := c.Open(t.Context(), reg, "pi", req); b != nil || !errors.Is(err, driver.ErrBusy) {
		t.Fatal("controller reused uncertain slot", err)
	}
	require.NoError(t, os.Chmod(filepath.Join(f.root, ".config", "mogu", "locks", "registry.lock"), 0600))
	mode(t, f, "normal")
	if err := s.Close(); err != nil {
		t.Fatal("cannot retry lease cleanup", err)
	}
	next, err := c.Open(t.Context(), reg, "pi", req)
	require.NoError(t, err)
	require.NoError(t, next.Close())
}
func TestMultiBackendPiSessionDriftIsLatched(t *testing.T) {
	for _, change := range []string{"wrong-path", "wrong-id"} {
		t.Run(change, func(t *testing.T) {
			f := setup(t)
			faultPeer(t, f)
			mode(t, f, "normal")
			b, err := f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1})
			require.NoError(t, err)
			defer b.Close()
			for _, state := range []string{change, "normal"} {
				mode(t, f, state)
				r, err := b.Send(t.Context(), driver.Input{OperationID: "op", Text: "never"})
				require.That(t, r.State == driver.NotWritten && errors.Is(err, driver.ErrHistory), r, err)
			}
			if err := b.Stop(t.Context()); !errors.Is(err, driver.ErrHistory) {
				t.Fatal("aborted unknown owner", err)
			}
			raw, err := os.ReadFile(filepath.Join(f.root, "fault-wire"))
			require.Thatf(t, err == nil && string(raw) == "get_state\nget_state\n", "unexpected native commands %q: %v", raw, err)
		})
	}
}
func TestMultiBackendPiCannotSealUnprovenLiveLeaf(t *testing.T) {
	f := setup(t)
	faultPeer(t, f)
	mode(t, f, "normal")
	b, err := f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	probe := b.(interface {
		ReadLiveHistory(context.Context, string) (driver.History, error)
	})
	for name, tree := range map[string]any{
		"absent":      map[string]any{"entries": []any{rec("a", "", "native seed")}},
		"missing":     map[string]any{"leafId": "unseen", "entries": []any{rec("a", "", "native seed")}},
		"cycle":       map[string]any{"leafId": "a", "entries": []any{rec("a", "a", "native seed")}},
		"duplicate":   map[string]any{"leafId": "a", "entries": []any{rec("a", "", "native seed"), rec("a", "", "other")}},
		"not-on-disk": map[string]any{"leafId": "b", "entries": []any{rec("a", "", "native seed"), rec("b", "a", "unflushed")}},
	} {
		t.Run(name, func(t *testing.T) {
			write(t, filepath.Join(f.root, "live-tree"), tree)
			h, err := probe.ReadLiveHistory(t.Context(), "")
			require.That(t, errors.Is(err, driver.ErrHistory) && h.Through == "" && len(h.Records) == 0, h, err)
		})
	}
}
func TestMultiBackendPiSealUsesLiveLeaf(t *testing.T) {
	f := setup(t)
	rows := []any{hdr(f.k.ID, f.cwd), rec("a", "", "base"), rec("b", "a", "active")}
	write(t, f.file, rows...)
	b, err := f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	probe := b.(interface {
		ReadLiveHistory(context.Context, string) (driver.History, error)
	})
	// The running fake still has b selected; an external append makes c
	// the cold disk leaf. Only b can be the authenticated seal point.
	fout, err := os.OpenFile(f.file, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	if err = json.NewEncoder(fout).Encode(rec("c", "a", "unrelated")); err != nil {
		t.Fatal(err)
	}
	if err = fout.Close(); err != nil {
		t.Fatal(err)
	}
	cold, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{})
	require.That(t, err == nil && cold.Through == "c", cold, err)
	hot, err := probe.ReadLiveHistory(t.Context(), "a")
	require.That(t, err == nil && hot.Through == "b" && len(hot.Records) == 1 && hot.Records[0].Text == "active", hot, err)
	fixed, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{After: "a", Through: "b"})
	require.That(t, err == nil && fixed.Fingerprint == hot.Fingerprint, fixed, err)
	if _, err := probe.ReadLiveHistory(t.Context(), "c"); !errors.Is(err, driver.ErrHistory) {
		t.Fatal("unrelated lower bound accepted", err)
	}
	// Same IDs and parent links but different persisted content cannot seal.
	rows[1] = rec("a", "", strings.Repeat("changed", 8))
	write(t, f.file, rows...)
	if _, err := probe.ReadLiveHistory(t.Context(), "a"); !errors.Is(err, driver.ErrHistory) {
		t.Fatal("unverified persisted ancestor", err)
	}
}
