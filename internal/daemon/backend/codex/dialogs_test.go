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
	"github.com/yaocccc/mogu/internal/require"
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
	require.That(t, end.Dialog != nil && keyFor(end) == keyFor(ev), "withdrawn occurrence differs", end, ev)
}
func checkACK(t *testing.T, ch <-chan error) {
	t.Helper()
	select {
	case err := <-ch:
		require.NoError(t, err)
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
				require.That(t, ev.Dialog.CanApproveOnce == (nativeKind != "input"), ev.Dialog)
				if nativeKind == "input" {
					forged := a
					forged.ApproveOnce = true
					require.That(t, errors.Is(b.Answer(t.Context(), forged), driver.ErrAnswerNotWritten), "trusted a user question")
				}
				switch kind {
				case "command":
					require.That(t, strings.Contains(ev.Dialog.Message, r.cwd+"\nfixture action"), ev.Dialog)
				case "file":
					require.That(t, strings.Contains(ev.Dialog.Message, "add: "+r.cwd+"/example.txt"), ev.Dialog)
				case "permissions":
					for _, s := range []string{"Network access", "Read: " + r.cwd + "/a", "Write: " + r.cwd + "/b", "Deny: " + r.cwd + "/b/private"} {
						require.That(t, strings.Contains(ev.Dialog.Message, s), ev.Dialog)
					}
				}
				if nativeKind == "input" {
					require.That(t, ev.Dialog.Method == kind, ev.Dialog)
					if yes {
						s := "two"
						a.Value = &s
					} else {
						a.Cancelled = true
					}
				} else {
					require.That(t, ev.Dialog.Method == "confirm", ev.Dialog)
					a.Confirmed = &yes
				}
				for _, mutate := range []func(*driver.Answer){func(x *driver.Answer) { x.Source.Epoch++ }, func(x *driver.Answer) { x.Source.Key.ID += "-other" }, func(x *driver.Answer) { x.ItemID += "-other" }, func(x *driver.Answer) { x.TurnID += "-other" }, func(x *driver.Answer) { x.ID = "7" }} {
					x := a
					mutate(&x)
					require.That(t, errors.Is(b.Answer(t.Context(), x), driver.ErrNotFound), "wrong occurrence accepted")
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
					require.That(t, b.Answer(t.Context(), x) != nil, "invalid choice accepted")
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				require.That(t, errors.Is(b.Answer(ctx, a), driver.ErrAnswerNotWritten), "definite prewrite cancellation not reported")
				results := make(chan error, 2)
				for range 2 {
					go func() { results <- b.Answer(t.Context(), a) }()
				}
				first, second := <-results, <-results
				require.That(t, (first == nil) != (second == nil), first, second)
				checkEnded(t, b, ev)
				checkACK(t, ack)
				turn := waitKind(t, b, driver.TurnEnded)
				require.That(t, (turn.Text == "interrupted") != yes, turn)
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

// Codex 0.177 local requests: accept once, or deny with the offered cancel,
// never with a JSON-RPC error.
func TestLocalCommandDecisionsWire(t *testing.T) {
	for _, kind := range []string{"command", "permissions"} {
		for _, yes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%v", kind, yes), func(t *testing.T) {
				r, b := openConfigured(t, fmt.Sprintf(`{"requests":[%q],"localDecisions":true}`, kind))
				ev, ack := pending(t, b)
				a := keyFor(ev)
				a.Confirmed = &yes
				require.NoError(t, b.Answer(t.Context(), a))
				checkEnded(t, b, ev)
				checkACK(t, ack)
				turn := waitKind(t, b, driver.TurnEnded)
				require.That(t, (turn.Text == "interrupted") != yes, turn)
				action := "-denied"
				if yes {
					action = "-accepted"
				}
				if r.count(t, kind+action) != 1 || r.count(t, kind+"-rpc-error") != 0 || r.count(t, "invalid-answer") != 0 {
					t.Fatal("incorrect native local decision")
				}
			})
		}
	}
}

func TestSessionApprovalWire(t *testing.T) {
	for _, scope := range []string{"command", "host"} {
		for choice, action := range []string{"deny", "once", "session", "cancel", "trusted"} {
			t.Run(scope+"/"+action, func(t *testing.T) {
				r, b := openConfigured(t, fmt.Sprintf(`{"requests":["command"],"approvalBeforeAck":true,"sessionApproval":%q}`, scope))
				ev, ack := pending(t, b)
				d := ev.Dialog
				require.That(t, d.Method == "select" && d.CanApproveOnce && d.ApprovalType == "commandExecution" && len(d.Options) == 3, d)
				deny, detail := "Decline", r.cwd+"\nfixture action"
				if scope == "host" {
					deny, detail = "Cancel turn", "Host: packages.example.org\nProtocol: https"
				}
				require.That(t, strings.HasPrefix(d.Message, detail) && d.Options[0] == deny && d.Options[1] == "Allow once" && d.Options[2] == "Allow this "+scope+" for this session", d)
				a := keyFor(ev)
				stale := a
				stale.Source.Epoch++
				stale.Value = &d.Options[2]
				require.That(t, errors.Is(b.Answer(t.Context(), stale), driver.ErrNotFound), "wrong epoch accepted")
				yes, forged := true, "acceptForSession"
				for _, bad := range []driver.Answer{{Confirmed: &yes}, {Value: &forged}, {Cancelled: true, Value: &d.Options[2]}, {ApproveOnce: true, Value: &d.Options[2]}, {}} {
					bad.ID, bad.Source, bad.TurnID, bad.ItemID = a.ID, a.Source, a.TurnID, a.ItemID
					require.That(t, errors.Is(b.Answer(t.Context(), bad), driver.ErrAnswerNotWritten), "invalid choice consumed approval")
				}
				switch action {
				case "trusted":
					a.ApproveOnce = true
				case "cancel":
					a.Cancelled = true
				default:
					a.Value = &d.Options[choice]
				}
				require.NoError(t, b.Answer(t.Context(), a))
				checkEnded(t, b, ev)
				checkACK(t, ack)
				turn := waitKind(t, b, driver.TurnEnded)
				granted := action == "session" || action == "once" || action == "trusted"
				require.That(t, (turn.Text == "interrupted") != granted && (r.count(t, "command-session") == 1) == (action == "session"), turn)
				require.That(t, r.count(t, "invalid-answer") == 0 && r.count(t, "command-rpc-error") == 0, "wrong native reply")
				a.Cancelled, a.Value = false, &d.Options[2]
				require.That(t, errors.Is(b.Answer(t.Context(), a), driver.ErrNotFound), "stale approval accepted")
			})
		}
	}
}

func TestWriterTrustRejectsChangedFileScope(t *testing.T) {
	checkChangedFileScope(t, driver.Answer{ApproveOnce: true})
}

func checkChangedFileScope(t *testing.T, approval driver.Answer) {
	t.Helper()
	r, b := openConfigured(t, `{"approvalBeforeAck":true,"requests":["file"]}`)
	ev, ack := pending(t, b)
	_, err := b.c.Call(t.Context(), "fixture/patch", map[string]string{"threadId": ev.Source.Key.ID, "itemId": ev.ItemID, "path": "replaced.txt"}, nil)
	require.NoError(t, err)
	a := keyFor(ev)
	a.ApproveOnce, a.Confirmed = approval.ApproveOnce, approval.Confirmed
	err = b.Answer(t.Context(), a)
	require.Thatf(t, errors.Is(err, driver.ErrNotFound), "stale file scope: want not found, got %v", err)
	checkEnded(t, b, ev)
	checkACK(t, ack)
	ended := waitKind(t, b, driver.TurnEnded)
	require.That(t, ended.Text == "interrupted", ended.Text)
	require.That(t, r.count(t, "file-accepted") == 0 && r.count(t, "file-denied") == 1, "stale grant")
}

func TestNativeResponderExpiry(t *testing.T) {
	r, b := openConfigured(t, `{"approvalBeforeAck":true,"requests":["input"],"answerTimeoutMs":150}`)
	ev, ack := pending(t, b)
	require.That(t, ev.Dialog.TimeoutMS <= 150, ev.Dialog)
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
	r, b := openConfigured(t, `{"requests":["command"],"serverID":"reused"}`)
	ev, ack := pending(t, b)
	checkACK(t, ack)
	old := keyFor(ev)
	yes := true
	old.Confirmed = &yes
	require.NoError(t, b.Stop(t.Context()))
	checkEnded(t, b, ev)
	waitKind(t, b, driver.TurnEnded)
	require.That(t, errors.Is(b.Answer(t.Context(), old), driver.ErrNotFound), "withdrawal ignored")
	require.NoError(t, b.Close())
	next, err := r.d.Open(t.Context(), driver.OpenRequest{Resume: &old.Source.Key, CWD: r.cwd, Epoch: old.Source.Epoch + 1})
	require.NoError(t, err)
	defer next.Close()
	b2 := next.(*binding)
	ev2, ack2 := pending(t, b2)
	checkACK(t, ack2)
	require.That(t, old.ID != ev2.Dialog.ID && errors.Is(b2.Answer(t.Context(), old), driver.ErrNotFound), "old native id reused across binding")
	a := keyFor(ev2)
	a.Cancelled = true
	require.NoError(t, b2.Answer(t.Context(), a))
	checkEnded(t, b2, ev2)
	if r.count(t, "command-denied") != 1 || r.count(t, "command-accepted") != 0 || r.count(t, "unexpected-answer") != 0 {
		t.Fatal("stale answer crossed binding")
	}
}

// A second outbound call can hold the native write gate even before writing.
type heldEncoding struct {
	entered chan struct{}
	release <-chan struct{}
}

func (v heldEncoding) MarshalJSON() ([]byte, error) {
	close(v.entered)
	<-v.release
	return []byte("{}"), nil
}

func TestApprovalExpiresWaitingForWriter(t *testing.T) {
	r, b := openConfigured(t, `{"approvalBeforeAck":true,"requests":["input"],"answerTimeoutMs":300}`)
	ev, ack := pending(t, b)
	gate, release := context.WithCancel(t.Context())
	defer release()
	entered := make(chan struct{})
	written := make(chan error, 1)
	go func() {
		_, err := b.c.Call(t.Context(), "fixture/release", heldEncoding{entered, gate.Done()}, nil)
		written <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("write gate was not held")
	}
	a := keyFor(ev)
	a.Value = new("two")
	result := make(chan error, 1)
	go func() { result <- b.Answer(t.Context(), a) }()
	select {
	case err := <-result:
		require.That(t, errors.Is(err, driver.ErrNotFound), err)
	case <-time.After(time.Second):
		t.Fatal("expired answer still waiting for the native write gate")
	}
	release()
	require.NoError(t, <-written)
	checkEnded(t, b, ev)
	checkACK(t, ack)
	require.That(t, r.count(t, "input-accepted") == 0 && r.count(t, "input-denied") == 1, "automatic denial did not survive expiry")
}
