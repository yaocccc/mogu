package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func startDeferredTestHandle(t *testing.T, items []view.Item, defs map[string]session.DeferredItem) (*Server, *handle) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	s := &Server{
		ctx:     ctx,
		cancel:  cancel,
		handles: map[string]*handle{},
		files:   map[string]*handle{},
		peers:   map[*peer]bool{},
		// Use the same global slot initialization as New when available.
		handoffSlots:  make(chan struct{}, 4),
		deferredSlots: make(chan struct{}, maxDeferredHydrations),
	}
	h := &handle{
		s:             s,
		id:            "sess-def",
		jobs:          make(chan func(), 64),
		done:          make(chan struct{}),
		arrived:       make(chan struct{}, 1),
		subs:          map[*peer]*transcriptWindow{},
		deferredItems: defs,
		state:         session.State{Items: items},
		snapshot:      proto.Snapshot{Revision: 1, Items: items},
	}
	s.handles[h.id] = h
	s.wg.Add(1)
	go h.loop()
	// Wait until handle.loop has completed initial publish so snapshot.Revision is stable.
	ready := make(chan struct{})
	require.That(t, h.post(func() { close(ready) }), "handle ready")
	<-ready
	t.Cleanup(func() {
		cancel()
		s.wg.Wait()
	})
	return s, h
}

func readPeerReply(t *testing.T, p *peer, timeout time.Duration) proto.Frame {
	t.Helper()
	select {
	case msg := <-p.out:
		var f proto.Frame
		require.NoError(t, json.Unmarshal(msg.data, &f))
		return f
	case <-time.After(timeout):
		t.Fatal("timed out waiting for peer reply")
		return proto.Frame{}
	}
}

func makeDeferredPayloadItem(id string, size int) (view.Item, view.Item, int) {
	base := view.Item{ID: id, Role: "user", Text: "prompt-" + id, MessageIndex: 1}
	full := base
	full.Images = []view.Image{{MimeType: "image/png", Data: strings.Repeat("A", size)}}
	extra := len(marshal(full)) - len(marshal(base))
	return base, full, extra
}

func TestDeferredHydrationCoalescesConcurrentRequests(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		base, full, extra := makeDeferredPayloadItem("step-0", 4096)
		var loads atomic.Int32
		started := make(chan struct{}, 32)
		release := make(chan struct{})

		defs := map[string]session.DeferredItem{
			base.ID: {
				ExtraBytes: extra,
				Load: func(ctx context.Context, it view.Item) (view.Item, error) {
					loads.Add(1)
					started <- struct{}{}
					select {
					case <-release:
						return full, nil
					case <-ctx.Done():
						return view.Item{}, ctx.Err()
					}
				},
			},
		}

		_, h := startDeferredTestHandle(t, []view.Item{base}, defs)
		p1 := &peer{ctx: t.Context(), out: make(chan outgoing, 32)}
		p2 := &peer{ctx: t.Context(), out: make(chan outgoing, 8)}

		subDone := make(chan struct{})
		require.That(t, h.post(func() {
			h.subscribeTestPeer(p1, proto.SessionRef{MaxBytes: defaultHistoryBytes})
			h.subscribeTestPeer(p2, proto.SessionRef{MaxBytes: defaultHistoryBytes})
			close(subDone)
		}), "subscribe post")
		<-subDone

		// Issue 16 simultaneous chunk requests for the same subscriber/item/revision
		// plus 2 from a second subscriber while the first Load is in flight.
		sent := make(chan struct{})
		require.That(t, h.post(func() {
			reqParams, err := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: 0, Revision: h.snapshot.Revision, Offset: 0})
			require.NoError(t, err)
			for i := range 16 {
				h.historyRequest(p1, proto.Frame{ID: uint64(i + 1), Method: proto.MethodSessionItemChunk, Params: reqParams})
			}
			for i := range 2 {
				h.historyRequest(p2, proto.Frame{ID: uint64(100 + i), Method: proto.MethodSessionItemChunk, Params: reqParams})
			}
			close(sent)
		}), "requests post")
		<-sent

		<-started
		// Wait until every goroutine in the bubble is durably blocked so any
		// erroneously spawned duplicate loader would have entered Load.
		synctest.Wait()
		close(release)

		wantChunk := marshal(full)
		wantFirst := wantChunk[:min(itemChunkBytes, len(wantChunk))]
		for range 16 {
			f := readPeerReply(t, p1, 2*time.Second)
			require.That(t, f.Error == nil, f.Error)
			var chunk proto.SessionItemChunk
			require.NoError(t, json.Unmarshal(f.Result, &chunk))
			require.That(t, bytes.Equal(chunk.Data, wantFirst) && chunk.Next == len(wantFirst), chunk)
		}
		for range 2 {
			f := readPeerReply(t, p2, 2*time.Second)
			require.That(t, f.Error == nil, f.Error)
			var chunk proto.SessionItemChunk
			require.NoError(t, json.Unmarshal(f.Result, &chunk))
			require.That(t, bytes.Equal(chunk.Data, wantFirst) && chunk.Next == len(wantFirst), chunk)
		}

		require.Thatf(t, loads.Load() == 1, "expected 1 coalesced hydration load, got %d", loads.Load())
	})
}

func TestDeferredHydrationSlotHeldUntilHandoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := &Server{ctx: t.Context(), deferredSlots: make(chan struct{}, 1)}
		h := newHandle(s, "", "")
		defer close(h.done)
		p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
		w := &transcriptWindow{}
		h.subs[p] = w
		base, full, extra := makeDeferredPayloadItem("image", 4096)
		h.snapshot.Items = []view.Item{base}
		h.readDeferredItemChunk(p, 1, w, proto.SessionItemChunkParams{}, session.DeferredItem{
			ExtraBytes: extra,
			Load:       func(context.Context, view.Item) (view.Item, error) { return full, nil },
		})

		// The worker has encoded the item, but the actor is still busy.
		synctest.Wait()
		require.That(t, len(s.deferredSlots) == 1, "payload waiting for actor lost its slot")
		(<-h.jobs)()
		h.ops.Wait()
		require.That(t, len(s.deferredSlots) == 0, "slot not released after handoff")
	})
}

func TestDeferredHydrationGlobalConcurrencyBound(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		items := make([]view.Item, 6)
		defs := make(map[string]session.DeferredItem, 6)
		var active, maxActive atomic.Int32
		started := make(chan struct{}, 6)
		release := make(chan struct{})

		for i := range 6 {
			base, full, extra := makeDeferredPayloadItem(fmt.Sprintf("step-%d", i), 2048)
			items[i] = base
			fullCopy := full
			defs[base.ID] = session.DeferredItem{
				ExtraBytes: extra,
				Load: func(ctx context.Context, _ view.Item) (view.Item, error) {
					cur := active.Add(1)
					for {
						prev := maxActive.Load()
						if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
							break
						}
					}
					defer active.Add(-1)
					started <- struct{}{}
					select {
					case <-release:
						return fullCopy, nil
					case <-ctx.Done():
						return view.Item{}, ctx.Err()
					}
				},
			}
		}

		_, h := startDeferredTestHandle(t, items, defs)
		p := &peer{ctx: t.Context(), out: make(chan outgoing, 16)}
		subDone := make(chan struct{})
		require.That(t, h.post(func() {
			h.subscribeTestPeer(p, proto.SessionRef{MaxBytes: defaultHistoryBytes})
			close(subDone)
		}), "subscribe")
		<-subDone

		sent := make(chan struct{})
		require.That(t, h.post(func() {
			for i := range 6 {
				params, _ := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: i, Revision: h.snapshot.Revision, Offset: 0})
				h.historyRequest(p, proto.Frame{ID: uint64(i + 1), Method: proto.MethodSessionItemChunk, Params: params})
			}
			close(sent)
		}), "send 6 distinct")
		<-sent

		// Wait for the bounded active slots to enter Load.
		for range 2 {
			<-started
		}
		synctest.Wait()
		close(release)

		var okCount, busyCount int
		for range 6 {
			f := readPeerReply(t, p, 2*time.Second)
			if f.Error == nil {
				okCount++
			} else if f.Error.Code == proto.CodeBusy {
				busyCount++
			} else {
				t.Fatalf("unexpected error: %+v", f.Error)
			}
		}
		require.Thatf(t, maxActive.Load() <= 2 && okCount == 2 && busyCount == 4,
			"expected bounded concurrency <= 2 (2 ok, 4 busy), got maxActive=%d ok=%d busy=%d", maxActive.Load(), okCount, busyCount)

		// Once active hydrations complete, global slots are fully released and reused.
		retryDone := make(chan struct{})
		require.That(t, h.post(func() {
			params, _ := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: 3, Revision: h.snapshot.Revision, Offset: 0})
			h.historyRequest(p, proto.Frame{ID: 99, Method: proto.MethodSessionItemChunk, Params: params})
			close(retryDone)
		}), "retry after slots released")
		<-retryDone
		fRetry := readPeerReply(t, p, 2*time.Second)
		require.That(t, fRetry.ID == 99 && fRetry.Error == nil, fRetry)
	})
}

func TestDeferredHydrationWaiterCapBounded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		base, full, extra := makeDeferredPayloadItem("step-0", 1024)
		var loads atomic.Int32
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		defs := map[string]session.DeferredItem{
			base.ID: {
				ExtraBytes: extra,
				Load: func(ctx context.Context, _ view.Item) (view.Item, error) {
					loads.Add(1)
					started <- struct{}{}
					select {
					case <-release:
						return full, nil
					case <-ctx.Done():
						return view.Item{}, ctx.Err()
					}
				},
			},
		}
		_, h := startDeferredTestHandle(t, []view.Item{base}, defs)
		total := maxDeferredWaiters + 5
		p := &peer{ctx: t.Context(), out: make(chan outgoing, total+2)}
		sent := make(chan struct{})
		require.That(t, h.post(func() {
			h.subscribeTestPeer(p, proto.SessionRef{MaxBytes: defaultHistoryBytes})
			params, _ := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: 0, Revision: h.snapshot.Revision, Offset: 0})
			for i := range total {
				h.historyRequest(p, proto.Frame{ID: uint64(i + 1), Method: proto.MethodSessionItemChunk, Params: params})
			}
			close(sent)
		}))
		<-sent
		<-started
		close(release)

		var okCount, busyCount int
		for range total {
			f := readPeerReply(t, p, 2*time.Second)
			if f.Error == nil {
				okCount++
			} else if f.Error.Code == proto.CodeBusy {
				busyCount++
			} else {
				t.Fatalf("unexpected error: %+v", f.Error)
			}
		}
		require.That(t, loads.Load() == 1 && okCount == maxDeferredWaiters && busyCount == 5, loads.Load(), okCount, busyCount)
	})
}

func TestDeferredHydrationCancellationRevisionAndCleanup(t *testing.T) {
	t.Parallel()
	// 1. Sole waiter cancel cancels Load ctx immediately.
	t.Run("sole_waiter_cancel", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			base, full, extra := makeDeferredPayloadItem("step-0", 1024)
			started := make(chan struct{}, 1)
			canceled := make(chan struct{}, 1)
			defs := map[string]session.DeferredItem{
				base.ID: {
					ExtraBytes: extra,
					Load: func(ctx context.Context, _ view.Item) (view.Item, error) {
						started <- struct{}{}
						<-ctx.Done()
						canceled <- struct{}{}
						return full, ctx.Err()
					},
				},
			}
			_, h := startDeferredTestHandle(t, []view.Item{base}, defs)
			pCtx, pCancel := context.WithCancel(t.Context())
			p := &peer{ctx: pCtx, out: make(chan outgoing, 4)}
			done := make(chan struct{})
			require.That(t, h.post(func() {
				h.subscribeTestPeer(p, proto.SessionRef{MaxBytes: defaultHistoryBytes})
				params, _ := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: 0, Revision: h.snapshot.Revision, Offset: 0})
				h.historyRequest(p, proto.Frame{ID: 1, Method: proto.MethodSessionItemChunk, Params: params})
				close(done)
			}))
			<-done
			<-started
			pCancel()
			<-canceled
		})
	})

	// 2. Shared flight: canceling one waiter must NOT cancel Load for surviving waiter.
	t.Run("shared_flight_one_waiter_cancels", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			base, full, extra := makeDeferredPayloadItem("step-0", 1024)
			var loads atomic.Int32
			started := make(chan struct{}, 2)
			release := make(chan struct{})
			defs := map[string]session.DeferredItem{
				base.ID: {
					ExtraBytes: extra,
					Load: func(ctx context.Context, _ view.Item) (view.Item, error) {
						loads.Add(1)
						started <- struct{}{}
						select {
						case <-release:
							return full, nil
						case <-ctx.Done():
							return view.Item{}, ctx.Err()
						}
					},
				},
			}
			_, h := startDeferredTestHandle(t, []view.Item{base}, defs)
			p1Ctx, p1Cancel := context.WithCancel(t.Context())
			p1 := &peer{ctx: p1Ctx, out: make(chan outgoing, 4)}
			p2 := &peer{ctx: t.Context(), out: make(chan outgoing, 4)}
			done := make(chan struct{})
			require.That(t, h.post(func() {
				h.subscribeTestPeer(p1, proto.SessionRef{MaxBytes: defaultHistoryBytes})
				h.subscribeTestPeer(p2, proto.SessionRef{MaxBytes: defaultHistoryBytes})
				params, _ := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: 0, Revision: h.snapshot.Revision, Offset: 0})
				h.historyRequest(p1, proto.Frame{ID: 1, Method: proto.MethodSessionItemChunk, Params: params})
				h.historyRequest(p2, proto.Frame{ID: 2, Method: proto.MethodSessionItemChunk, Params: params})
				close(done)
			}))
			<-done
			<-started
			p1Cancel()
			synctest.Wait()
			close(release)
			f2 := readPeerReply(t, p2, 2*time.Second)
			require.That(t, f2.Error == nil && loads.Load() == 1, f2.Error, loads.Load())
		})
	})

	// 3. Revision change cancels in-flight Load and replies CodeConflict immediately.
	t.Run("revision_change_cancels_flight", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			base, full, extra := makeDeferredPayloadItem("step-0", 1024)
			started := make(chan struct{}, 1)
			canceled := make(chan struct{}, 1)
			defs := map[string]session.DeferredItem{
				base.ID: {
					ExtraBytes: extra,
					Load: func(ctx context.Context, _ view.Item) (view.Item, error) {
						started <- struct{}{}
						<-ctx.Done()
						canceled <- struct{}{}
						return full, ctx.Err()
					},
				},
			}
			_, h := startDeferredTestHandle(t, []view.Item{base}, defs)
			p := &peer{ctx: t.Context(), out: make(chan outgoing, 8)}
			done := make(chan struct{})
			require.That(t, h.post(func() {
				h.subscribeTestPeer(p, proto.SessionRef{MaxBytes: defaultHistoryBytes})
				params, _ := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: 0, Revision: h.snapshot.Revision, Offset: 0})
				h.historyRequest(p, proto.Frame{ID: 1, Method: proto.MethodSessionItemChunk, Params: params})
				close(done)
			}))
			<-done
			<-started

			// Advance revision via emitProjectedPatch.
			revDone := make(chan struct{})
			require.That(t, h.post(func() {
				nextItems := append(slices.Clone(h.snapshot.Items), view.Item{ID: "step-1", Role: "assistant", Text: "hi"})
				h.snapshot.Revision++
				h.snapshot.Items = nextItems
				h.emitPatch(proto.Patch{Session: h.id, Revision: h.snapshot.Revision, Items: &proto.ItemsPatch{Start: 1, Items: nextItems[1:]}})
				close(revDone)
			}))
			<-revDone

			<-canceled
			// Expect a CodeConflict reply (plus the patch event).
			sawConflict := false
			for range 2 {
				f := readPeerReply(t, p, 2*time.Second)
				if f.ID == 1 {
					require.That(t, f.Error != nil && f.Error.Code == proto.CodeConflict, f.Error)
					sawConflict = true
				}
			}
			require.That(t, sawConflict, "did not receive CodeConflict for stale revision")
		})
	})

	// 4. Unsubscribe cancels sole waiter's Load and replies unavailable.
	t.Run("unsubscribe_cancels_flight", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			base, full, extra := makeDeferredPayloadItem("step-0", 1024)
			started := make(chan struct{}, 1)
			canceled := make(chan struct{}, 1)
			defs := map[string]session.DeferredItem{
				base.ID: {
					ExtraBytes: extra,
					Load: func(ctx context.Context, _ view.Item) (view.Item, error) {
						started <- struct{}{}
						<-ctx.Done()
						canceled <- struct{}{}
						return full, ctx.Err()
					},
				},
			}
			_, h := startDeferredTestHandle(t, []view.Item{base}, defs)
			p := &peer{ctx: t.Context(), out: make(chan outgoing, 4)}
			done := make(chan struct{})
			require.That(t, h.post(func() {
				h.subscribeTestPeer(p, proto.SessionRef{MaxBytes: defaultHistoryBytes})
				params, _ := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: 0, Revision: h.snapshot.Revision, Offset: 0})
				h.historyRequest(p, proto.Frame{ID: 1, Method: proto.MethodSessionItemChunk, Params: params})
				close(done)
			}))
			<-done
			<-started

			unsub := make(chan struct{})
			require.That(t, h.post(func() {
				h.removeSubscriber(p)
				close(unsub)
			}))
			<-unsub

			<-canceled
			f := readPeerReply(t, p, 2*time.Second)
			require.That(t, f.ID == 1 && f.Error != nil && f.Error.Code == proto.CodeUnavailable, f)
		})
	})

	// 5. Handle retirement cancels in-flight Load and replies unavailable.
	t.Run("retire_cancels_flight", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			base, full, extra := makeDeferredPayloadItem("step-0", 1024)
			started := make(chan struct{}, 1)
			canceled := make(chan struct{}, 1)
			defs := map[string]session.DeferredItem{
				base.ID: {
					ExtraBytes: extra,
					Load: func(ctx context.Context, _ view.Item) (view.Item, error) {
						started <- struct{}{}
						<-ctx.Done()
						canceled <- struct{}{}
						return full, ctx.Err()
					},
				},
			}
			_, h := startDeferredTestHandle(t, []view.Item{base}, defs)
			p := &peer{ctx: t.Context(), out: make(chan outgoing, 8)}
			done := make(chan struct{})
			require.That(t, h.post(func() {
				h.subscribeTestPeer(p, proto.SessionRef{MaxBytes: defaultHistoryBytes})
				params, _ := json.Marshal(proto.SessionItemChunkParams{Session: h.id, Index: 0, Revision: h.snapshot.Revision, Offset: 0})
				h.historyRequest(p, proto.Frame{ID: 1, Method: proto.MethodSessionItemChunk, Params: params})
				close(done)
			}))
			<-done
			<-started

			retireDone := make(chan struct{})
			require.That(t, h.post(func() {
				h.retire("test")
				close(retireDone)
			}))
			<-retireDone

			<-canceled
			sawReply := false
			for range 2 {
				f := readPeerReply(t, p, 2*time.Second)
				if f.ID == 1 {
					require.That(t, f.Error != nil && f.Error.Code == proto.CodeUnavailable, f)
					sawReply = true
				}
			}
			require.That(t, sawReply, "did not receive unavailable reply on retire")
		})
	})
}
