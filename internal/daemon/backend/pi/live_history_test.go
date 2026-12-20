//go:build unix

package pi

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// This native RPC peer can change its in-memory identity without touching
// the selected session inode.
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
    data = {'sessionFile':path if mode != 'wrong-path' else path+'.other', 'sessionId':'wrong' if mode == 'wrong-id' else 'seed-id'}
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

func TestMultiBackendPiStartupRejectsWrongIdentity(t *testing.T) {
	f := setup(t)
	faultPeer(t, f)
	mode(t, f, "wrong-id")
	req := driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1}
	b, err := f.d.Open(t.Context(), req)
	require.That(t, b == nil && errors.Is(err, driver.ErrHistory), "accepted an unauthenticated writer", b, err)
	mode(t, f, "normal")
	req.Epoch++
	next, err := f.d.Open(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, next.Close())
}

func TestDraftDriftDoesNotPoisonWriterCleanup(t *testing.T) {
	f := setup(t)
	faultPeer(t, f)
	ctx := t.Context()
	mode(t, f, "normal")
	open := func() driver.Binding {
		t.Helper()
		rel, err := f.d.ReserveCreatePath(f.cwd)
		require.NoError(t, err)
		b, err := f.d.Open(ctx, driver.OpenRequest{CWD: f.cwd, CreatePath: rel, RecordLease: func(string) error { return nil }})
		require.NoError(t, err)
		return b
	}
	b := open()
	k := b.Source().Key
	mode(t, f, "wrong-id")
	in, err := b.Send(ctx, driver.Input{OperationID: "changed", Text: "never"})
	require.That(t, errors.Is(err, driver.ErrHistory) && in.State == driver.NotWritten, in, err)
	mode(t, f, "normal")
	require.NoError(t, b.Close())
	require.That(t, f.d.DiscardEmptyDraft(ctx, k, f.cwd) != nil, "lost ownership must veto disposal")
	_, _, err = f.d.InspectDraft(ctx, k, f.cwd)
	require.That(t, err != nil, "unverified draft was eligible for publication")
	other := open()
	require.That(t, other.Source().Key != k, "reused the suspect storage identity")
	require.NoError(t, other.Close())
	require.NoError(t, f.d.DiscardEmptyDraft(ctx, other.Source().Key, f.cwd))
}

func TestMultiBackendPiSessionDriftIsLatched(t *testing.T) {
	for _, change := range []string{"wrong-path", "wrong-id"} {
		t.Run(change, func(t *testing.T) {
			f := setup(t)
			faultPeer(t, f)
			mode(t, f, "normal")
			b := f.resume(t, t.Context())
			defer b.Close()
			for _, state := range []string{change, "normal"} {
				mode(t, f, state)
				r, err := b.Send(t.Context(), driver.Input{OperationID: "op", Text: "never"})
				require.That(t, r.State == driver.NotWritten && errors.Is(err, driver.ErrHistory), r, err)
			}
			err := b.Stop(t.Context())
			require.That(t, errors.Is(err, driver.ErrHistory), "aborted unknown owner", err)
			raw, err := os.ReadFile(filepath.Join(f.root, "fault-wire"))
			require.Thatf(t, err == nil && string(raw) == "get_state\nget_state\n", "unexpected native commands %q: %v", raw, err)
		})
	}
}
func TestMultiBackendPiCannotSealUnprovenLiveLeaf(t *testing.T) {
	f := setup(t)
	faultPeer(t, f)
	mode(t, f, "normal")
	b := f.resume(t, t.Context())
	defer b.Close()
	probe := b.(driver.LiveHistoryReader)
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
	b := f.resume(t, t.Context())
	defer b.Close()
	probe := b.(driver.LiveHistoryReader)
	// The running fake still has b selected; an external append makes c
	// the cold disk leaf. Only b can be the authenticated seal point.
	fout, err := os.OpenFile(f.file, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	require.NoError(t, json.NewEncoder(fout).Encode(rec("c", "a", "unrelated")))
	require.NoError(t, fout.Close())
	cold, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{})
	require.That(t, err == nil && cold.Through == "c", cold, err)
	hot, err := probe.ReadLiveHistory(t.Context(), "a")
	require.That(t, err == nil && hot.Through == "b" && len(hot.Records) == 1 && hot.Records[0].Text == "active", hot, err)
	fixed, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{After: "a", Through: "b"})
	require.That(t, err == nil && fixed.Fingerprint == hot.Fingerprint, fixed, err)
	_, err = probe.ReadLiveHistory(t.Context(), "c")
	require.That(t, errors.Is(err, driver.ErrHistory), "unrelated lower bound accepted", err)
	// Same IDs and parent links but different persisted content cannot seal.
	rows[1] = rec("a", "", strings.Repeat("changed", 8))
	write(t, f.file, rows...)
	_, err = probe.ReadLiveHistory(t.Context(), "a")
	require.That(t, errors.Is(err, driver.ErrHistory), "unverified persisted ancestor", err)
}
