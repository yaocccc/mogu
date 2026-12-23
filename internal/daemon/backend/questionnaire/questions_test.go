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
