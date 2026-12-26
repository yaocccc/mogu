//go:build unix

package codex

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// An untrusted project is not an untrusted thread ID. Exercise both the
// public single-page API and the scanner's independent metadata walk.
func TestUnlocatedNativePage(t *testing.T) {
	t.Parallel()
	r := setup(t)
	r.config(t, `{"pageSize":1}`)
	keys := make([]driver.NativeKey, 0, 2)
	for _, at := range []int{2, 1} {
		b := r.open(t, nil)
		k := b.Source().Key
		keys = append(keys, k)
		require.NoError(t, b.Close())
		p := filepath.Join(r.home, "fixture-threads", k.ID+".json")
		raw, e := os.ReadFile(p)
		require.NoError(t, e)
		var row map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &row))
		row["createdAt"], _ = json.Marshal(at)
		if at == 2 {
			row["cwd"] = json.RawMessage(`{"unexpected":"not a directory"}`)
		}
		raw, _ = json.Marshal(row)
		require.NoError(t, os.WriteFile(p, raw, 0600))
	}
	first, e := r.d.Discover(t.Context(), "")
	require.That(t, e == nil && first.Next != "" && len(first.Entries) == 1 && first.Entries[0] == (driver.Metadata{Key: keys[0]}), first, e)
	last, e := r.d.Discover(t.Context(), first.Next)
	require.That(t, e == nil && last.Next == "" && len(last.Entries) == 1 && last.Entries[0] == (driver.Metadata{Key: keys[1], CWD: r.cwd}), last, e)
	n := 0
	e = r.d.NewMetadataWalk()(t.Context(), func(m driver.Metadata, _ int64, p *driver.NativeKey) error {
		require.That(t, n < 2 && m.Key == keys[n] && (n != 0 || m.CWD == "") && (n != 1 || m.CWD == r.cwd) && p == nil, n, m, p)
		n++
		return nil
	})
	require.That(t, e == nil && n == 2, n, e)
	for _, cwd := range []string{"", r.cwd} {
		b, e := r.d.Open(t.Context(), driver.OpenRequest{Resume: &keys[0], CWD: cwd, Epoch: 1})
		require.That(t, e != nil && b == nil, "resumed unlocated thread", cwd, e)
	}
	require.That(t, r.count(t, "create") == 2 && r.count(t, "thread/resume") == 0 && r.count(t, "turn/start") == 0, "metadata adopted a directory or started a writer")
}

func TestMetadataScanNeverLoadsThread(t *testing.T) {
	t.Parallel()
	r := setup(t)
	r.config(t, `{"pageSize":1}`)
	a := r.open(t, nil)
	b := r.open(t, nil)
	require.NoError(t, a.Close())
	require.NoError(t, b.Close())
	k := b.Source().Key
	f := filepath.Join(r.home, "fixture-threads", k.ID+".json")
	raw, e := os.ReadFile(f)
	require.NoError(t, e)
	var h map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &h))
	h["forkedFromId"], _ = json.Marshal(a.src.Key.ID)
	raw, _ = json.Marshal(h)
	require.NoError(t, os.WriteFile(f, raw, 0600))
	n := 0
	e = r.d.NewMetadataWalk()(t.Context(), func(m driver.Metadata, at int64, parent *driver.NativeKey) error {
		n++
		require.That(t, at > 0 && m.CWD == r.cwd, at, m.CWD)
		require.That(t, m.Key != k || (parent != nil && *parent == a.src.Key), "lost native parent")
		return nil
	})
	require.That(t, e == nil && n == 2 && r.count(t, "thread/resume") == 0 && r.count(t, "thread/read") == 0 && r.count(t, "thread/list") == 2, n, e)
	require.NoError(t, os.Remove(f))
	e = r.d.ProbeMetadata(t.Context(), k)
	require.That(t, errors.Is(e, driver.ErrNotFound), e)
}
