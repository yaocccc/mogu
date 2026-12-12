package driver

import (
	"context"
	"errors"
	"time"
)

// AwaitReadback retries a read-only probe after native acceptance. A missing
// or temporarily unavailable record can lag the ACK. Conflicting evidence,
// loss of ownership and any other error stop immediately. Never retry Send.
func AwaitReadback(ctx context.Context, read func() error) error {
	var err error
	for _, delay := range []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond, 350 * time.Millisecond} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = read()
		if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrUnavailable) {
			break
		}
	}
	return err
}
