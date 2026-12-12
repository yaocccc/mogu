//go:build unix

package codex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func pending(t *testing.T, b *binding) (driver.Event, <-chan error) {
	t.Helper()
	ch := make(chan error, 1)
	go func() {
		rec, err := b.Send(t.Context(), input("decision"))
		if err == nil && rec.State != driver.Accepted {
			err = fmt.Errorf("receipt %v", rec.State)
		}
		ch <- err
	}()
	ev := waitKind(t, b, driver.ApprovalRequested)
	if ev.Dialog == nil || ev.Dialog.ID == "" || ev.TurnID == "" || ev.ItemID == "" || ev.Source != b.Source() || ev.Dialog.TimeoutMS <= 0 {
		t.Fatal("incomplete dialog", ev)
	}
	return ev, ch
}
func keyFor(ev driver.Event) driver.Answer {
	return driver.Answer{ID: ev.Dialog.ID, Source: ev.Source, TurnID: ev.TurnID, ItemID: ev.ItemID}
}
func checkEnded(t *testing.T, b *binding, ev driver.Event) {
	t.Helper()
	end := waitKind(t, b, driver.ApprovalEnded)
	if end.Dialog == nil || keyFor(end) != keyFor(ev) {
		t.Fatal("withdrawn occurrence differs", end, ev)
	}
}
func checkACK(t *testing.T, ch <-chan error) {
	t.Helper()
	select {
	case err := <-ch:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing turn ACK")
	}
}

func TestNativeResponderBeforeACK(t *testing.T) {
	for _, kind := range []string{"command", "file", "permissions", "input", "select"} {
		for _, yes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%v", kind, yes), func(t *testing.T) {
				r := setup(t)
				nativeKind := kind
				if kind == "select" {
					nativeKind = "input"
				}
				r.config(t, fmt.Sprintf(`{"serverID":7,"approvalBeforeAck":true,"requests":[%q],"choiceOptions":%t,"pathPermissions":true,"expectedInput":"two"}`, nativeKind, kind == "select"))
				b := r.open(t, nil)
				ev, ack := pending(t, b)
				select {
				case <-ack:
					t.Fatal("turn ACK preceded its required decision")
				default:
				}
				a := keyFor(ev)
				switch kind {
				case "command":
					if !strings.Contains(ev.Dialog.Message, r.cwd+"\nfixture action") {
						t.Fatal(ev.Dialog)
					}
				case "file":
					if !strings.Contains(ev.Dialog.Message, "add: "+r.cwd+"/example.txt") {
						t.Fatal(ev.Dialog)
					}
				case "permissions":
					for _, s := range []string{"Network access", "Read: " + r.cwd + "/a", "Write: " + r.cwd + "/b", "Deny: " + r.cwd + "/b/private"} {
						if !strings.Contains(ev.Dialog.Message, s) {
							t.Fatal(ev.Dialog)
						}
					}
				}
				if nativeKind == "input" {
					if ev.Dialog.Method != kind {
						t.Fatal(ev.Dialog)
					}
					if yes {
						s := "two"
						a.Value = &s
					} else {
						a.Cancelled = true
					}
				} else {
					if ev.Dialog.Method != "confirm" {
						t.Fatal(ev.Dialog)
					}
					a.Confirmed = &yes
				}
				for _, mutate := range []func(*driver.Answer){func(x *driver.Answer) { x.Source.Epoch++ }, func(x *driver.Answer) { x.Source.Key.ID += "-other" }, func(x *driver.Answer) { x.ItemID += "-other" }, func(x *driver.Answer) { x.TurnID += "-other" }, func(x *driver.Answer) { x.ID = "7" }} {
					x := a
					mutate(&x)
					if !errors.Is(b.Answer(t.Context(), x), driver.ErrNotFound) {
						t.Fatal("wrong occurrence accepted")
					}
				}
				if kind == "input" && yes {
					x := a
					tooLong := strings.Repeat("x", 8193)
					x.Value = &tooLong
					if err := b.Answer(t.Context(), x); !errors.Is(err, driver.ErrAnswerNotWritten) {
						t.Fatal("oversized answer consumed a pending request", err)
					}
				}
				if kind == "select" && yes {
					x := a
					v := "not offered"
					x.Value = &v
					if b.Answer(t.Context(), x) == nil {
						t.Fatal("invalid choice accepted")
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if !errors.Is(b.Answer(ctx, a), driver.ErrAnswerNotWritten) {
					t.Fatal("definite prewrite cancellation not reported")
				}
				results := make(chan error, 2)
				for range 2 {
					go func() { results <- b.Answer(t.Context(), a) }()
				}
				first, second := <-results, <-results
				if (first == nil) == (second == nil) {
					t.Fatal(first, second)
				}
				checkEnded(t, b, ev)
				checkACK(t, ack)
				turn := waitKind(t, b, driver.TurnEnded)
				if (turn.Text == "interrupted") == yes {
					t.Fatal(turn)
				}
				action := "-denied"
				if yes {
					action = "-accepted"
				}
				if r.count(t, nativeKind+action) != 1 || r.count(t, "invalid-answer") != 0 || r.count(t, "unexpected-answer") != 0 {
					t.Fatal("incorrect native frame or duplicate")
				}
			})
		}
	}
}
func TestNativeResponderExpiry(t *testing.T) {
	r := setup(t)
	r.config(t, `{"approvalBeforeAck":true,"requests":["input"],"answerTimeoutMs":150}`)
	b := r.open(t, nil)
	ev, ack := pending(t, b)
	if ev.Dialog.TimeoutMS > 150 {
		t.Fatal(ev.Dialog)
	}
	checkEnded(t, b, ev)
	checkACK(t, ack)
	a := keyFor(ev)
	s := "late"
	a.Value = &s
	if !errors.Is(b.Answer(t.Context(), a), driver.ErrNotFound) || r.count(t, "input-accepted") != 0 || r.count(t, "input-denied") != 1 || r.count(t, "invalid-answer") != 0 {
		t.Fatal("expired input was not cancelled exactly once")
	}
}
func TestNativeResponderWithdrawalAndEpoch(t *testing.T) {
	r := setup(t)
	r.config(t, `{"requests":["command"],"serverID":"reused"}`)
	b := r.open(t, nil)
	ev, ack := pending(t, b)
	checkACK(t, ack)
	old := keyFor(ev)
	yes := true
	old.Confirmed = &yes
	if err := b.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkEnded(t, b, ev)
	waitKind(t, b, driver.TurnEnded)
	if !errors.Is(b.Answer(t.Context(), old), driver.ErrNotFound) {
		t.Fatal("withdrawal ignored")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := r.d.Open(t.Context(), driver.OpenRequest{Resume: &old.Source.Key, CWD: r.cwd, Epoch: old.Source.Epoch + 1})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	b2 := next.(*binding)
	ev2, ack2 := pending(t, b2)
	checkACK(t, ack2)
	if old.ID == ev2.Dialog.ID || !errors.Is(b2.Answer(t.Context(), old), driver.ErrNotFound) {
		t.Fatal("old native id reused across binding")
	}
	a := keyFor(ev2)
	a.Cancelled = true
	if err = b2.Answer(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	checkEnded(t, b2, ev2)
	if r.count(t, "command-denied") != 1 || r.count(t, "command-accepted") != 0 || r.count(t, "unexpected-answer") != 0 {
		t.Fatal("stale answer crossed binding")
	}
}
