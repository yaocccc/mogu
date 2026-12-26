package codex

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestApprovalExpiresWhileWriting(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"command", "file"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			r, b := openConfigured(t, `{"approvalBeforeAck":true,"requests":["`+kind+`"],"blockApprovalRead":true}`)
			ev, ack := pending(t, b)
			b.mu.Lock()
			d := b.dialogs[ev.Dialog.ID]
			d.deadline = time.Now().Add(80 * time.Millisecond)
			d.timer.Reset(time.Until(d.deadline))
			b.mu.Unlock()
			a := keyFor(ev)
			a.ApproveOnce = true
			result := make(chan error, 1)
			go func() { result <- b.Answer(t.Context(), a) }()
			// The request has passed validation and been consumed by the
			// transport, but the native peer cannot drain stdin yet.
			for d.req.Pending() && time.Now().Before(d.deadline) {
				time.Sleep(time.Millisecond)
			}
			require.That(t, !d.req.Pending() && time.Now().Before(d.deadline), "writer never reached the blocked pipe")
			time.Sleep(time.Until(d.deadline) + 30*time.Millisecond)
			require.NoError(t, os.WriteFile(filepath.Join(r.home, "resume-approval-read"), nil, 0600))
			err := <-result
			if err == nil {
				checkACK(t, ack)
			}
			require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && r.count(t, kind+"-accepted") == 0, "expired approval reached native peer", err, r.count(t, kind+"-accepted"))
		})
	}
}
