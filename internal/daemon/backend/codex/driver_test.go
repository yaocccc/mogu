//go:build unix

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/require"
)

func TestOpenWithoutNativeScopeNeverAttemptsCreation(t *testing.T) {
	// An invalid scope fails before even starting the metadata process.
	d := new(Driver)
	req := driver.OpenRequest{CWD: t.TempDir(), Epoch: 1}
	b, err := d.Open(t.Context(), req)
	require.Thatf(t, b == nil && errors.Is(err, driver.ErrCreateNotWritten), "creation failure: binding=%v err=%v", b, err)
	req.Resume = &driver.NativeKey{Kind: "codex", ID: "old"}
	b, err = d.Open(t.Context(), req)
	require.Thatf(t, b == nil && err != nil && !errors.Is(err, driver.ErrCreateNotWritten), "resume failure: binding=%v err=%v", b, err)
}

type rig struct {
	d               *Driver
	root, home, cwd string
}

func setup(t testing.TB) *rig {
	t.Helper()
	r, e := os.MkdirTemp("/tmp", "mogu-e2e.")
	require.NoError(t, e)
	t.Cleanup(func() { _ = os.RemoveAll(r) })
	for _, n := range []string{"home", "codex", "work"} {
		require.NoError(t, os.Mkdir(filepath.Join(r, n), 0700))
	}
	t.Setenv("HOME", filepath.Join(r, "home"))
	t.Setenv("CODEX_HOME", filepath.Join(r, "codex"))
	_, f, _, _ := runtime.Caller(0)
	bin := filepath.Join(filepath.Dir(f), "../../../../tests/fake_codex_app_server.py")
	d, e := New(Config{Bin: bin, Home: filepath.Join(r, "codex")})
	require.NoError(t, e)
	return &rig{d, r, filepath.Join(r, "codex"), filepath.Join(r, "work")}
}
func openConfigured(t *testing.T, config string) (*rig, *binding) {
	t.Helper()
	r := setup(t)
	r.config(t, config)
	return r, r.open(t, nil)
}

func (r *rig) config(t testing.TB, s string) {
	t.Helper()
	path := filepath.Join(r.home, "fixture.json")
	require.NoError(t, os.WriteFile(path+".new", []byte(s), 0600))
	require.NoError(t, os.Rename(path+".new", path))
}
func (r *rig) open(t testing.TB, k *driver.NativeKey) *binding {
	t.Helper()
	b, e := r.d.Open(t.Context(), driver.OpenRequest{Epoch: 3, CWD: r.cwd, Resume: k})
	require.NoError(t, e)
	t.Cleanup(func() {
		if e := b.Close(); e != nil {
			t.Error(e)
		}
	})
	return b.(*binding)
}
func (r *rig) count(t *testing.T, m string) int {
	t.Helper()
	f, e := os.Open(filepath.Join(r.home, "fixture-counts.jsonl"))
	if errors.Is(e, os.ErrNotExist) {
		return 0
	}
	require.NoError(t, e)
	defer f.Close()
	d := json.NewDecoder(f)
	n := 0
	for d.More() {
		var x struct{ Action string }
		require.NoError(t, d.Decode(&x))
		if x.Action == m {
			n++
		}
	}
	return n
}
func waitKind(t *testing.T, b *binding, k driver.EventKind) driver.Event {
	t.Helper()
	ctx, c := context.WithTimeout(t.Context(), 5*time.Second)
	defer c()
	for {
		select {
		case e, ok := <-b.Events():
			require.That(t, ok, "stream ended before", k)
			if e.Kind == k {
				return e
			}
		case <-ctx.Done():
			t.Fatal("no event", k)
		}
	}
}
func input(s string) driver.Input {
	return driver.Input{Provider: provider, Model: "codex-fixture", Thinking: "high", OperationID: "op", Intent: "next", Text: s}
}

func TestWriterIgnoresLegacyLockDirectory(t *testing.T) {
	r := setup(t)
	dir := filepath.Join(r.root, "home", ".config", "mogu")
	require.NoError(t, os.MkdirAll(dir, 0700))
	// A regular file makes even a privileged test process unable to use
	// the old locks/codex directory. Never repair or remove it.
	path := filepath.Join(dir, "locks")
	require.NoError(t, os.WriteFile(path, []byte("legacy"), 0600))
	b := r.open(t, nil)
	key := b.Source().Key
	require.NoError(t, b.Close())
	b = r.open(t, &key)
	rec, err := b.Send(t.Context(), input("still writable"))
	require.That(t, err == nil && rec.State == driver.Accepted, rec, err)
	waitKind(t, b, driver.TurnEnded)
	require.NoError(t, b.Close())
	proof, err := r.d.AcquireIdle(t.Context(), key)
	require.NoError(t, err)
	require.NoError(t, proof.Check())
	require.NoError(t, proof.Close())
	data, err := os.ReadFile(path)
	require.That(t, err == nil && string(data) == "legacy", err)
}

func TestNativeCatalogAndExecution(t *testing.T) {
	r := setup(t)
	r.config(t, `{"pageSize":1,"historyMode":"paginated","partialTurns":true}`)
	ctx := t.Context()
	ms, e := r.d.RouteModels(ctx, r.cwd)
	require.That(t, e == nil && len(ms) == 2 && ms[0].Default && !ms[1].Default && r.count(t, "model/list") == 2 && r.count(t, "create") == 0, ms, e)
	b := r.open(t, nil)
	k := b.Source().Key
	x := r.open(t, nil)
	require.That(t, x.Source().Key != k, "identity collision")
	p, e := r.d.Discover(ctx, "")
	require.That(t, e == nil && len(p.Entries) == 1 && p.Next != "", p, e)
	z, e := r.d.Discover(ctx, p.Next)
	require.That(t, e == nil && len(z.Entries) == 1 && z.Next == "" && z.Entries[0] != p.Entries[0], z, e)
	rec, e := b.Send(ctx, input("hello"))
	require.That(t, e == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, e)
	ev := waitKind(t, b, driver.MessageUpdated)
	require.That(t, ev.TurnID == rec.TurnID, ev)
	end := waitKind(t, b, driver.TurnEnded)
	require.That(t, end.Text == "", end)
	hist, e := r.d.ReadHistory(ctx, k, driver.Span{})
	require.That(t, e == nil && len(hist.Records) == 2 && hist.Records[0].Text == "hello" && hist.Records[1].Text == "fixture answer", hist, e)
	require.That(t, r.count(t, "thread/items/list") != 0 && r.count(t, "thread/resume") == 0 && r.count(t, "turn/start") == 1, "wrong native method counts")
	require.NoError(t, b.Close())
	y := r.open(t, &k)
	require.That(t, (y.Source().Key == k) && r.count(t, "thread/resume") == 1, "resume did not bind identity")
}
func TestNativeMarkdownSinglePrompt(t *testing.T) {
	body, err := handoff.Markdown([]handoff.Record{{Role: "user", Text: "summary", PublicText: true, Required: true}}, "real input", 4096)
	require.NoError(t, err)
	for _, mode := range []string{"unsupported", "readable", "opaque", "lostAck"} {
		t.Run(mode, func(t *testing.T) {
			r := setup(t)
			r.config(t, `{"injection":"`+mode+`"}`)
			ctx := t.Context()
			b := r.open(t, nil)
			k := b.Source().Key
			before, e := b.ReadLiveHistory(ctx, "")
			require.That(t, e == nil && before.Through == "" && before.Fingerprint != "", "missing empty history", e)
			rec, e := b.Send(ctx, input(body))
			require.That(t, e == nil && rec.State == driver.Accepted && rec.TurnID != "" && rec.MessageID == "", rec, e)
			end := waitKind(t, b, driver.TurnEnded)
			require.That(t, end.TurnID == rec.TurnID, "completed unrelated turn")
			h, e := r.d.ReadHistory(ctx, k, driver.Span{})
			require.That(t, e == nil && len(h.Records) == 2 && h.Fingerprint != before.Fingerprint, h, e)
			row := h.Records[0]
			require.That(t, row.ID != "" && row.Parent == before.Through && row.Role == "user" && row.Text == body && h.Records[1].Parent == row.ID, "wrong native prompt")
			require.That(t, r.count(t, "turn/start") == 1 && r.count(t, "inject") == 0, "duplicate injection or prompt")
		})
	}
}
func TestNativeSteerAbortUnknown(t *testing.T) {
	r := setup(t)
	r.config(t, `{"holdTurn":true}`)
	ctx := t.Context()
	b := r.open(t, nil)
	in := input("first")
	rec, e := b.Send(ctx, in)
	require.NoError(t, e)
	ok, e := b.ConfirmIdle(ctx)
	require.That(t, e == nil && !ok, ok, e)
	in.Intent = "steer"
	in.Text = "second"
	in.Thinking = "low"
	got, e := b.Send(ctx, in)
	require.That(t, e != nil && got.State == driver.NotWritten, got, e)
	in.Thinking = "high"
	got, e = b.Send(ctx, in)
	require.That(t, e == nil && got.TurnID == rec.TurnID, got, e)
	require.NoError(t, b.Stop(ctx))
	ev := waitKind(t, b, driver.TurnEnded)
	require.That(t, ev.TurnID == rec.TurnID && ev.Text == "interrupted", ev)
	r.config(t, `{"lostTurnAck":true}`)
	in.Intent = "next"
	lost, e := b.Send(ctx, in)
	require.That(t, errors.Is(e, driver.ErrDeliveryUnknown) && lost.State == driver.Unknown, lost, e)
	require.That(t, r.count(t, "turn/start") == 2 && r.count(t, "turn/steer") == 1 && r.count(t, "turn/interrupt") == 1, "wrong side effects")
}
