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
)

func TestOpenWithoutNativeScopeNeverAttemptsCreation(t *testing.T) {
	// An invalid scope fails before even starting the metadata process.
	d := new(Driver)
	req := driver.OpenRequest{CWD: t.TempDir(), Epoch: 1}
	if b, err := d.Open(t.Context(), req); b != nil || !errors.Is(err, driver.ErrCreateNotWritten) {
		t.Fatalf("creation failure: binding=%v err=%v", b, err)
	}
	req.Resume = &driver.NativeKey{Kind: "codex", ID: "old"}
	if b, err := d.Open(t.Context(), req); b != nil || err == nil || errors.Is(err, driver.ErrCreateNotWritten) {
		t.Fatalf("resume failure: binding=%v err=%v", b, err)
	}
}

type rig struct {
	d               *Driver
	root, home, cwd string
}

func setup(t *testing.T) *rig {
	t.Helper()
	r, e := os.MkdirTemp("/tmp", "mogu-e2e.")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(r) })
	for _, n := range []string{"home", "codex", "work"} {
		if e = os.Mkdir(filepath.Join(r, n), 0700); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("HOME", filepath.Join(r, "home"))
	t.Setenv("CODEX_HOME", filepath.Join(r, "codex"))
	_, f, _, _ := runtime.Caller(0)
	bin := filepath.Join(filepath.Dir(f), "../../../../tests/fake_codex_app_server.py")
	d, e := New(Config{Bin: bin, Home: filepath.Join(r, "codex")})
	if e != nil {
		t.Fatal(e)
	}
	return &rig{d, r, filepath.Join(r, "codex"), filepath.Join(r, "work")}
}
func (r *rig) config(t *testing.T, s string) {
	t.Helper()
	path := filepath.Join(r.home, "fixture.json")
	if e := os.WriteFile(path+".new", []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Rename(path+".new", path); e != nil {
		t.Fatal(e)
	}
}
func (r *rig) open(t *testing.T, k *driver.NativeKey) *binding {
	t.Helper()
	b, e := r.d.Open(t.Context(), driver.OpenRequest{Epoch: 3, CWD: r.cwd, Resume: k})
	if e != nil {
		t.Fatal(e)
	}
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
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	n := 0
	for d.More() {
		var x struct{ Action string }
		if e := d.Decode(&x); e != nil {
			t.Fatal(e)
		}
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
			if !ok {
				t.Fatal("stream ended before", k)
			}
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
func TestNativeCatalogAndExecution(t *testing.T) {
	r := setup(t)
	r.config(t, `{"pageSize":1,"historyMode":"paginated","partialTurns":true}`)
	ctx := t.Context()
	ms, e := r.d.RouteModels(ctx, r.cwd)
	if e != nil || len(ms) != 2 || !ms[0].Default || ms[1].Default || r.count(t, "model/list") != 2 || r.count(t, "create") != 0 {
		t.Fatal(ms, e)
	}
	b := r.open(t, nil)
	k := b.Source().Key
	x := r.open(t, nil)
	if x.Source().Key == k {
		t.Fatal("identity collision")
	}
	p, e := r.d.Discover(ctx, "")
	if e != nil || len(p.Entries) != 1 || p.Next == "" {
		t.Fatal(p, e)
	}
	z, e := r.d.Discover(ctx, p.Next)
	if e != nil || len(z.Entries) != 1 || z.Next != "" || z.Entries[0] == p.Entries[0] {
		t.Fatal(z, e)
	}
	if _, e = r.d.Open(ctx, driver.OpenRequest{Epoch: 4, CWD: r.cwd, Resume: &k}); !errors.Is(e, driver.ErrBusy) {
		t.Fatal(e)
	}
	rec, e := b.Send(ctx, input("hello"))
	if e != nil || rec.State != driver.Accepted || rec.TurnID == "" {
		t.Fatal(rec, e)
	}
	if ev := waitKind(t, b, driver.MessageUpdated); ev.TurnID != rec.TurnID {
		t.Fatal(ev)
	}
	end := waitKind(t, b, driver.TurnEnded)
	if end.Text != "" {
		t.Fatal(end)
	}
	hist, e := r.d.ReadHistory(ctx, k, driver.Span{})
	if e != nil || len(hist.Records) != 2 || hist.Records[0].Text != "hello" || hist.Records[1].Text != "fixture answer" {
		t.Fatal(hist, e)
	}
	if r.count(t, "thread/items/list") == 0 || r.count(t, "thread/resume") != 0 || r.count(t, "turn/start") != 1 {
		t.Fatal("wrong native method counts")
	}
	if e = b.Close(); e != nil {
		t.Fatal(e)
	}
	y := r.open(t, &k)
	if !(y.Source().Key == k) || r.count(t, "thread/resume") != 1 {
		t.Fatal("resume did not bind identity")
	}
}
func TestNativePrefixEvidence(t *testing.T) {
	for _, mode := range []string{"unsupported", "readable", "opaque", "lostAck"} {
		t.Run(mode, func(t *testing.T) {
			r := setup(t)
			r.config(t, `{"injection":"`+mode+`"}`)
			ctx := t.Context()
			b := r.open(t, nil)
			k := b.Source().Key
			before, e := b.ReadLiveHistory(ctx, "")
			if e != nil {
				t.Fatal(e)
			}
			in := input("summary\nreal input")
			in.PrefixStart = &driver.Span{Fingerprint: before.Fingerprint}
			bad := *in.PrefixStart
			bad.Fingerprint = "changed"
			wrong := in
			wrong.PrefixStart = &bad
			if rec, e := b.Send(ctx, wrong); e == nil || rec.State != driver.NotWritten {
				t.Fatal(rec, e)
			}
			rec, e := b.Send(ctx, in)
			if e != nil || rec.State != driver.Accepted || rec.MessageID == "" {
				t.Fatal(rec, e)
			}
			waitKind(t, b, driver.TurnEnded)
			h, row, e := r.d.ReadAcceptedInput(ctx, k, rec)
			if e != nil || h.Fingerprint != before.Fingerprint || row.Text != in.Text {
				t.Fatal(h, row, e)
			}
			if _, e = r.d.RecoverReceipt(ctx, k, "other-turn", rec.MessageID); e == nil {
				t.Fatal("accepted mismatched receipt")
			}
			if r.count(t, "turn/start") != 1 || r.count(t, "inject") != 0 {
				t.Fatal("duplicate injection or prompt")
			}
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
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := b.ConfirmIdle(ctx); e != nil || ok {
		t.Fatal(ok, e)
	}
	in.Intent = "steer"
	in.Text = "second"
	in.Thinking = "low"
	if got, e := b.Send(ctx, in); e == nil || got.State != driver.NotWritten {
		t.Fatal(got, e)
	}
	in.Thinking = "high"
	got, e := b.Send(ctx, in)
	if e != nil || got.TurnID != rec.TurnID {
		t.Fatal(got, e)
	}
	if e := b.Stop(ctx); e != nil {
		t.Fatal(e)
	}
	if ev := waitKind(t, b, driver.TurnEnded); ev.TurnID != rec.TurnID || ev.Text != "interrupted" {
		t.Fatal(ev)
	}
	r.config(t, `{"lostTurnAck":true}`)
	in.Intent = "next"
	lost, e := b.Send(ctx, in)
	if !errors.Is(e, driver.ErrDeliveryUnknown) || lost.State != driver.Unknown {
		t.Fatal(lost, e)
	}
	if r.count(t, "turn/start") != 2 || r.count(t, "turn/steer") != 1 || r.count(t, "turn/interrupt") != 1 {
		t.Fatal("wrong side effects")
	}
}
