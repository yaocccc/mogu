package daemon

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestUsagePollDemandAndRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		snapshots := make(chan []string, 8)
		feed := newUsageFeed(ctx, 2, "test", func(v []string) any { return v }, func(v []string) {
			snapshots <- v
		})
		feed.interval = time.Minute
		var slow, fast atomic.Int32
		go feed.poll(0, func(ctx context.Context) []string {
			if slow.Add(1) == 1 {
				<-ctx.Done()
				return []string{"stale"}
			}
			return []string{"first"}
		})
		go feed.poll(1, func(context.Context) []string {
			fast.Add(1)
			return []string{"second"}
		})
		check := func(calls int32, want ...string) {
			t.Helper()
			synctest.Wait()
			if a, b := slow.Load(), fast.Load(); a != calls || b != calls {
				t.Fatalf("calls: slow %d fast %d, want %d each", a, b, calls)
			}
			if want != nil {
				if len(snapshots) != 1 || !slices.Equal(<-snapshots, want) {
					t.Fatalf("expected one change to %v", want)
				}
			} else if len(snapshots) != 0 {
				t.Fatalf("unexpected change: %v", <-snapshots)
			}
		}
		check(0)
		feed.setPlugin(true)
		check(1, "second") // the slow instance does not delay the other
		// Cancel the blocked read and immediately restore demand. Neither a
		// stale result nor an early retry may escape the cancelled round.
		feed.setPlugin(false)
		feed.setPlugin(true)
		time.Sleep(59 * time.Second)
		check(1)
		time.Sleep(time.Second)
		check(2, "first", "second")
		feed.setPlugin(false)
		time.Sleep(2 * time.Minute)
		check(2)
	})
}
