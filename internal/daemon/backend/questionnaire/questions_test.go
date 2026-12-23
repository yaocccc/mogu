package questionnaire

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPumpCloseReleasesStagedAndActiveCommands(t *testing.T) {
	t.Run("staged start unblocks Ask", func(t *testing.T) {
		inbox := make(Inbox)
		p := Pump{Emit: func(driver.Event) bool { return true }}
		errCh := make(chan error, 1)
		go func() {
			_, err := inbox.Ask(t.Context(), "s", []askquestion.Question{{Text: "Pick one?"}})
			errCh <- err
		}()
		cmd := <-inbox
		p.Stage(cmd, 10)
		// Withdraw leaves staged commands untouched; Close must reject them.
		require.That(t, p.Withdraw())
		p.Close()
		p.Close() // idempotent

		select {
		case err := <-errCh:
			require.That(t, errors.Is(err, driver.ErrClosed), err)
		case <-time.After(time.Second):
			t.Fatal("Ask remained blocked after Pump.Close")
		}
	})

	t.Run("staged answer unblocks Send", func(t *testing.T) {
		inbox := make(Inbox)
		p := Pump{Emit: func(driver.Event) bool { return true }}
		done, joined := make(chan struct{}), make(chan struct{})
		errCh := make(chan error, 1)
		go func() {
			ans := driver.Answer{ID: "mcp:1", Cancelled: true}
			errCh <- inbox.Send(t.Context(), Command{Answer: &ans}, done, joined)
		}()
		cmd := <-inbox
		p.Stage(cmd, 5)
		p.Close()

		select {
		case err := <-errCh:
			require.That(t, errors.Is(err, driver.ErrClosed), err)
		case <-time.After(time.Second):
			t.Fatal("Send remained blocked after Pump.Close")
		}
	})

	t.Run("active Ask closes without emitting", func(t *testing.T) {
		inbox := make(Inbox)
		emitted := 0
		p := Pump{Emit: func(driver.Event) bool {
			emitted++
			return true
		}}
		errCh := make(chan error, 1)
		go func() {
			_, err := inbox.Ask(context.Background(), "s", []askquestion.Question{{Text: "Ready?"}})
			errCh <- err
		}()
		cmd := <-inbox
		require.That(t, p.Handle(cmd, "turn-1"))
		require.That(t, emitted == 1)

		p.Close()
		p.Close()
		require.That(t, emitted == 1, "Close must not emit on a closing stream")
		select {
		case err := <-errCh:
			require.That(t, errors.Is(err, driver.ErrClosed), err)
		case <-time.After(time.Second):
			t.Fatal("active Ask remained blocked after Pump.Close")
		}
	})
}

func TestPumpFailedEndOnTeardownDoesNotDoubleClose(t *testing.T) {
	inbox := make(Inbox)
	p := Pump{
		Emit: func(e driver.Event) bool {
			return e.Kind != driver.ApprovalEnded
		},
	}
	defer func() {
		p.Close()
		p.Close()
	}()

	done := make(chan error, 1)
	go func() {
		_, err := inbox.Ask(t.Context(), "session", []askquestion.Question{{Text: "Pick?"}})
		done <- err
	}()

	require.That(t, p.Handle(<-inbox, "turn"), "start failed")
	require.That(t, !p.Withdraw(), "closed stream accepted ApprovalEnded")

	select {
	case err := <-done:
		require.That(t, errors.Is(err, driver.ErrClosed), err)
	case <-time.After(time.Second):
		t.Fatal("Ask stranded")
	}
}

func TestPumpFailedRequestAndReplacementUnblockAllCallers(t *testing.T) {
	t.Run("ApprovalRequested failure unblocks Ask without bogus withdraw", func(t *testing.T) {
		inbox := make(Inbox)
		var ended int
		p := Pump{Emit: func(e driver.Event) bool {
			if e.Kind == driver.ApprovalEnded {
				ended++
			}
			return false
		}}
		done := make(chan error, 1)
		go func() {
			_, err := inbox.Ask(t.Context(), "s", []askquestion.Question{{Text: "Pick?"}})
			done <- err
		}()
		require.That(t, !p.Handle(<-inbox, "turn"))
		select {
		case err := <-done:
			require.That(t, errors.Is(err, driver.ErrClosed), err)
		case <-time.After(time.Second):
			t.Fatal("Ask stranded after failed ApprovalRequested")
		}
		require.That(t, p.Withdraw() && ended == 0, "unemitted prompt emitted ApprovalEnded", ended)
		p.Close()
		p.Close()
	})

	for _, failKind := range []driver.EventKind{driver.ApprovalEnded, driver.ApprovalRequested} {
		t.Run("replace active fails on "+string(failKind), func(t *testing.T) {
			inbox := make(Inbox)
			started := 0
			ended := 0
			p := Pump{Emit: func(e driver.Event) bool {
				if e.Kind == driver.ApprovalRequested {
					started++
					return started == 1 || failKind != driver.ApprovalRequested
				}
				if e.Kind == driver.ApprovalEnded {
					ended++
					return failKind != driver.ApprovalEnded
				}
				return true
			}}
			firstDone := make(chan error, 1)
			go func() {
				_, err := inbox.Ask(t.Context(), "s", []askquestion.Question{{Text: "First?"}})
				firstDone <- err
			}()
			require.That(t, p.Handle(<-inbox, "turn-1"))

			secondDone := make(chan error, 1)
			go func() {
				_, err := inbox.Ask(t.Context(), "s", []askquestion.Question{{Text: "Second?"}})
				secondDone <- err
			}()
			require.That(t, !p.Handle(<-inbox, "turn-2"))

			for name, ch := range map[string]chan error{"first": firstDone, "second": secondDone} {
				select {
				case err := <-ch:
					require.That(t, errors.Is(err, driver.ErrClosed), name, err)
				case <-time.After(time.Second):
					t.Fatalf("%s Ask stranded after replacement Emit failure", name)
				}
			}
			endedBeforeTeardown := ended
			require.That(t, p.Withdraw() && ended == endedBeforeTeardown, "teardown emitted bogus ApprovalEnded")
			p.Close()
			p.Close()
		})
	}
}

func TestPumpMultiStepAdvanceAndTeardown(t *testing.T) {
	askTwo := []askquestion.Question{
		{Text: "First?", Options: []string{"A", "B"}},
		{Text: "Second?", Options: []string{"X", "Y"}},
	}
	sendAnswer := func(t *testing.T, p *Pump, e driver.Event, value string) {
		t.Helper()
		ans := driver.Answer{ID: e.Dialog.ID, TurnID: e.TurnID, ItemID: e.ItemID, Value: &value}
		ack := make(chan error, 1)
		require.That(t, p.Handle(Command{Answer: &ans, ack: ack, ctx: t.Context()}, e.TurnID))
		require.NoError(t, <-ack)
	}

	t.Run("complete multi-step delivers once and tolerates failed final end", func(t *testing.T) {
		for _, failFinalEnd := range []bool{false, true} {
			name := "normal"
			if failFinalEnd {
				name = "failed-final-end"
			}
			t.Run(name, func(t *testing.T) {
				inbox := make(Inbox)
				var last driver.Event
				ends := 0
				p := Pump{Emit: func(e driver.Event) bool {
					if e.Kind == driver.ApprovalRequested {
						last = e
						return true
					}
					if e.Kind == driver.ApprovalEnded {
						ends++
						return !failFinalEnd || ends < 3
					}
					return true
				}}
				type askOut struct {
					resp askquestion.Response
					err  error
				}
				out := make(chan askOut, 1)
				go func() {
					r, err := inbox.Ask(t.Context(), "s", askTwo)
					out <- askOut{r, err}
				}()
				require.That(t, p.Handle(<-inbox, "turn"))
				sendAnswer(t, &p, last, "A")
				select {
				case r := <-out:
					t.Fatalf("closed result prematurely after step 1: %+v", r)
				default:
				}
				sendAnswer(t, &p, last, "Y")
				select {
				case r := <-out:
					t.Fatalf("closed result prematurely before review confirm: %+v", r)
				default:
				}
				confirm := confirmAnswers
				ans := driver.Answer{ID: last.Dialog.ID, TurnID: last.TurnID, ItemID: last.ItemID, Value: &confirm}
				ack := make(chan error, 1)
				ok := p.Handle(Command{Answer: &ans, ack: ack, ctx: t.Context()}, last.TurnID)
				require.NoError(t, <-ack)
				require.That(t, ok == !failFinalEnd, ok, failFinalEnd)
				select {
				case r := <-out:
					require.NoError(t, r.err)
					require.That(t, !r.resp.Cancelled && len(r.resp.Answers) == 2 && r.resp.Answers[0][0] == "A" && r.resp.Answers[1][0] == "Y", r.resp)
				case <-time.After(time.Second):
					t.Fatal("confirmed response not delivered")
				}
				// Replaying the same answer must fail and never send a duplicate response.
				replayAck := make(chan error, 1)
				require.That(t, p.Handle(Command{Answer: &ans, ack: replayAck, ctx: t.Context()}, last.TurnID))
				require.That(t, errors.Is(<-replayAck, driver.ErrClosed))
				p.Close()
				p.Close()
			})
		}
	})

	for _, failKind := range []driver.EventKind{driver.ApprovalEnded, driver.ApprovalRequested} {
		t.Run("mid-step failure on "+string(failKind), func(t *testing.T) {
			inbox := make(Inbox)
			var last driver.Event
			requests := 0
			p := Pump{Emit: func(e driver.Event) bool {
				if e.Kind == driver.ApprovalRequested {
					requests++
					if requests == 1 {
						last = e
						return true
					}
					return failKind != driver.ApprovalRequested
				}
				if e.Kind == driver.ApprovalEnded {
					return failKind != driver.ApprovalEnded
				}
				return true
			}}
			done := make(chan error, 1)
			go func() {
				_, err := inbox.Ask(t.Context(), "s", askTwo)
				done <- err
			}()
			require.That(t, p.Handle(<-inbox, "turn"))
			val := "A"
			ans := driver.Answer{ID: last.Dialog.ID, TurnID: last.TurnID, ItemID: last.ItemID, Value: &val}
			ack := make(chan error, 1)
			require.That(t, !p.Handle(Command{Answer: &ans, ack: ack, ctx: t.Context()}, last.TurnID))
			require.NoError(t, <-ack)
			select {
			case err := <-done:
				require.That(t, errors.Is(err, driver.ErrClosed), err)
			case <-time.After(time.Second):
				t.Fatal("Ask stranded on mid-step Emit failure")
			}
			p.Close()
			p.Close()
		})
	}
}

func TestPumpCancelledAskAndWithdrawIdempotence(t *testing.T) {
	inbox := make(Inbox)
	p := Pump{Emit: func(driver.Event) bool { return true }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := inbox.Ask(ctx, "s", []askquestion.Question{{Text: "Cancel me?"}})
		done <- err
	}()
	cmd := <-inbox
	cancel()
	require.That(t, cmd.StartCancelled())
	cmd.Reject()
	select {
	case err := <-done:
		require.That(t, errors.Is(err, context.Canceled) || errors.Is(err, driver.ErrClosed), err)
	case <-time.After(time.Second):
		t.Fatal("cancelled Ask stranded")
	}
	require.That(t, p.Withdraw())
	p.Close()
	p.Close()
}
