package codex

import (
	"context"
	"time"
)

// replyGrace is called under mu. Once a blocking request has been answered
// or withdrawn, don't leave a missing receipt waiting for its former UI TTL.
func (b *binding) replyGrace() {
	if b.sending {
		b.ackBase = time.Now().Add(b.ackWait)
	}
	b.signal()
}

func (b *binding) watchACK(ctx context.Context, cancel context.CancelFunc) {
	for {
		b.mu.Lock()
		deadline := b.ackBase
		for _, d := range b.dialogs {
			if d.turn == b.active && !d.answered {
				if grace := d.deadline.Add(b.ackWait); grace.After(deadline) {
					deadline = grace
				}
			}
		}
		wait := time.Until(deadline)
		wake := b.wake
		if wait <= 0 {
			// Linearize expiry against admission of a verified dialog.
			cancel()
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
