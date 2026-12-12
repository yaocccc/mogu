//go:build unix

package codex

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
)

func TestNativeDriverContract(t *testing.T) {
	drivertest.RunContract(t, func(t *testing.T) drivertest.Fixture {
		r := setup(t)
		b := r.open(t, nil)
		k := b.Source().Key
		if _, e := b.Send(t.Context(), input("seed")); e != nil {
			t.Fatal(e)
		}
		waitKind(t, b, driver.TurnEnded)
		if e := b.Close(); e != nil {
			t.Fatal(e)
		}
		r.config(t, `{"holdTurn":true}`)
		absent, e := r.d.scope.Key("not-a-thread")
		if e != nil {
			t.Fatal(e)
		}
		return drivertest.Fixture{Driver: r.d, Key: k, Missing: absent, CWD: r.cwd, Text: "fixture answer"}
	})
}
func TestNativeNoDowngrade(t *testing.T) {
	r := setup(t)
	if _, e := New(Config{Home: r.home, Args: []string{"--unsafe"}}); e == nil {
		t.Fatal("accepted arguments")
	}
	in := input("private")
	r.config(t, `{"contextWindow":null}`)
	if _, e := r.d.PrefixBudget(t.Context(), r.cwd, in); !errors.Is(e, driver.ErrUnavailable) {
		t.Fatal(e)
	}
	b := r.open(t, nil)
	in.Model = "absent"
	if rec, e := b.Send(t.Context(), in); e == nil || rec.State != driver.NotWritten {
		t.Fatal(rec, e)
	}
	if r.count(t, "turn/start") != 0 {
		t.Fatal("fell back to another model")
	}
	r.config(t, `{"archived":true}`)
	old := r.open(t, nil)
	k := old.src.Key
	if e := old.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e := r.d.Open(t.Context(), driver.OpenRequest{Epoch: 4, Resume: &k, CWD: r.cwd}); !errors.Is(e, driver.ErrNotFound) {
		t.Fatal(e)
	}
	if r.count(t, "thread/resume") != 0 {
		t.Fatal("resumed archived item")
	}
}
