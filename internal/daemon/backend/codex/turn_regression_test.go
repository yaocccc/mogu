//go:build unix

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func TestCompletedBeforeHistoryVisible(t *testing.T) {
	r := setup(t)
	r.config(t, `{"staleTerminalOnce":true}`)
	b := r.open(t, nil)
	rec, err := b.Send(t.Context(), input("one turn"))
	if err != nil || rec.State != driver.Accepted {
		t.Fatal(rec, err)
	}
	stable := waitKind(t, b, driver.HistoryStable)
	if stable.ItemID == "" || stable.TurnID != rec.TurnID || waitKind(t, b, driver.TurnEnded).TurnID != rec.TurnID || r.count(t, "turn/start") != 1 {
		t.Fatal("expected one verified turn", stable)
	}
}

func TestTurnDiagnosticThenFailedAllowsExplicitSubmit(t *testing.T) {
	r := setup(t)
	r.config(t, `{"failTurn":true}`)
	b := r.open(t, nil)
	rec, err := b.Send(t.Context(), input("first"))
	if err != nil || rec.State != driver.Accepted {
		t.Fatal(rec, err)
	}
	var diagnostic, toolFailed bool
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
events:
	for {
		select {
		case ev, ok := <-b.Events():
			raw, _ := json.Marshal(ev)
			if !ok || strings.Contains(string(raw), "SYNTHETIC_PRIVATE_DIAGNOSTIC") || ev.Kind == driver.BindingError {
				t.Fatal("unsafe live event", ev.Kind)
			}
			switch ev.Kind {
			case driver.TurnDiagnostic:
				diagnostic = ev.TurnID == rec.TurnID && ev.Text == "Codex turn error"
			case driver.ToolUpdated:
				toolFailed = toolFailed || ev.Display != nil && ev.Display.Failed
			case driver.TurnEnded:
				if ev.TurnID != rec.TurnID || ev.Text != "failed" || !diagnostic || !toolFailed {
					t.Fatal("unverified failure", ev.Kind)
				}
				break events
			}
		case <-ctx.Done():
			t.Fatal("missing failed terminal")
		}
	}

	spans, err := r.d.ReadProjectedSpans(t.Context(), b.src.Key, []driver.Span{{}}, session.TimelinePreparation())
	if err != nil || len(spans) != 1 || spans[0].Err != nil {
		t.Fatal("cold read", err)
	}
	raw, _ := json.Marshal(spans)
	if strings.Contains(string(raw), "SYNTHETIC_PRIVATE_DIAGNOSTIC") || !strings.Contains(string(raw), "MCP tool failed") || !strings.Contains(string(raw), "Codex turn error") {
		t.Fatal("unsafe or missing diagnostic in cold transcript")
	}
	if n := r.count(t, "turn/start"); n != 1 {
		t.Fatal("unexpected resubmission", n)
	}
	r.config(t, `{}`)
	next, err := b.Send(t.Context(), input("explicit second"))
	if err != nil || next.State != driver.Accepted || next.TurnID == rec.TurnID || waitKind(t, b, driver.TurnEnded).Text != "" || r.count(t, "turn/start") != 2 {
		t.Fatal(next, err)
	}
}

func TestFilePatchScopeAtApproval(t *testing.T) {
	r := setup(t)
	r.config(t, `{"approvalBeforeAck":true,"requests":["file"],"patchBeforeRequest":true}`)
	b := r.open(t, nil)
	ev, ack := pending(t, b)
	if !strings.Contains(ev.Dialog.Message, "update: "+r.cwd+"/updated.txt") || strings.Contains(ev.Dialog.Message, "example.txt") {
		t.Fatal(ev.Dialog.Message)
	}
	a := keyFor(ev)
	yes := true
	a.Confirmed = &yes
	if err := b.Answer(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	checkACK(t, ack)
	waitKind(t, b, driver.TurnEnded)
	if r.count(t, "file-accepted") != 1 {
		t.Fatal("missing exact grant")
	}
}

func TestFilePatchInvalidatesOpenApproval(t *testing.T) {
	r := setup(t)
	r.config(t, `{"approvalBeforeAck":true,"requests":["file"]}`)
	b := r.open(t, nil)
	ev, ack := pending(t, b)
	_, err := b.c.Call(t.Context(), "fixture/patch", map[string]string{"threadId": ev.Source.Key.ID, "itemId": ev.ItemID, "path": "replaced.txt"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := keyFor(ev)
	yes := true
	a.Confirmed = &yes
	if err := b.Answer(t.Context(), a); !errors.Is(err, driver.ErrNotFound) {
		t.Fatal("stale scope", err)
	}
	checkEnded(t, b, ev)
	checkACK(t, ack)
	if waitKind(t, b, driver.TurnEnded).Text != "interrupted" || r.count(t, "file-accepted") != 0 || r.count(t, "file-denied") != 1 {
		t.Fatal("stale grant")
	}
}

func TestPreACKDialogRespectsCallerDeadline(t *testing.T) {
	r := setup(t)
	r.config(t, `{"approvalBeforeAck":true,"requests":["command"]}`)
	b := r.open(t, nil)
	b.ackWait = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	ch := make(chan error, 1)
	go func() {
		rec, err := b.Send(ctx, input("expires"))
		if err == nil && rec.State != driver.Accepted {
			err = errors.New("missing receipt")
		}
		ch <- err
	}()
	ev := waitKind(t, b, driver.ApprovalRequested)
	if ev.Dialog.TimeoutMS <= int(b.ackWait.Milliseconds()) || ev.Dialog.TimeoutMS >= 1000 {
		t.Fatal("incorrect UI TTL", ev.Dialog.TimeoutMS)
	}
	checkEnded(t, b, ev)
	checkACK(t, ch)
	if r.count(t, "command-denied") != 1 || r.count(t, "turn/start") != 1 || r.count(t, "command-accepted") != 0 {
		t.Fatal("did not safely expire original request")
	}
}

func TestSlowPreACKDialog(t *testing.T) {
	for _, mode := range []string{"lateAnswer", "cancel", "withdraw", "withdrawMissingACK"} {
		t.Run(mode, func(t *testing.T) {
			r := setup(t)
			cfg := `{"approvalBeforeAck":true,"requests":["command"],"ackOnWithdrawal":true}`
			if mode == "withdrawMissingACK" {
				cfg = `{"approvalBeforeAck":true,"requests":["command"]}`
			}
			r.config(t, cfg)
			b := r.open(t, nil)
			b.ackWait = 150 * time.Millisecond
			ev, ack := pending(t, b)
			wait := 2 * b.ackWait
			if time.Duration(ev.Dialog.TimeoutMS)*time.Millisecond <= wait {
				t.Fatal("unusable dialog TTL")
			}
			select {
			case err := <-ack:
				t.Fatal("receipt timed out while actionable", err)
			case <-time.After(wait):
			}
			a := keyFor(ev)
			yes := true
			a.Confirmed = &yes
			switch mode {
			case "withdraw", "withdrawMissingACK":
				if err := b.Stop(t.Context()); err != nil {
					t.Fatal(err)
				}
				checkEnded(t, b, ev)
				if err := b.Answer(t.Context(), a); !errors.Is(err, driver.ErrNotFound) {
					t.Fatal("withdrawn approval", err)
				}
				if r.count(t, "command-accepted")+r.count(t, "command-denied") != 0 {
					t.Fatal("answered withdrawn request")
				}
			default:
				if mode == "cancel" {
					a.Confirmed = nil
					a.Cancelled = true
				}
				if err := b.Answer(t.Context(), a); err != nil {
					t.Fatal(err)
				}
				checkEnded(t, b, ev)
				action := "command-accepted"
				if mode == "cancel" {
					action = "command-denied"
				}
				if r.count(t, action) != 1 {
					t.Fatal("missing native reply", action)
				}
			}
			if mode == "withdrawMissingACK" {
				select {
				case err := <-ack:
					if !errors.Is(err, driver.ErrDeliveryUnknown) {
						t.Fatal(err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("unbounded missing ACK")
				}
			} else {
				checkACK(t, ack)
			}
			if r.count(t, "turn/start") != 1 || r.count(t, "unexpected-answer") != 0 {
				t.Fatal("unexpected write")
			}
		})
	}
}
