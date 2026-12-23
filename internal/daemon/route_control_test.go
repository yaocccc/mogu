//go:build linux

package daemon

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type controlDriver struct {
	*drivertest.Fake
	mu                       sync.Mutex
	openStarted, openRelease chan struct{}
	openErr                  error
	initialState             *driver.StateUpdate
	admitted, release        chan struct{}
	admittedClosed           bool
	releaseClosed            bool
	compactErr               error
	openCalls                atomic.Int32
	compactCalls             atomic.Int32
	dequeues                 atomic.Int32
	commandsCalls            atomic.Int32
	stopCalls                atomic.Int32
}

type controlBinding struct {
	driver.Binding
	d       *controlDriver
	initial *driver.StateUpdate
	closed  atomic.Bool
}

func (b *controlBinding) InitialState() *driver.StateUpdate { return b.initial }

func (d *controlDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	d.openCalls.Add(1)
	d.mu.Lock()
	started, release, openErr, initial := d.openStarted, d.openRelease, d.openErr, d.initialState
	d.openStarted = nil
	d.mu.Unlock()
	if started != nil {
		close(started)
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if openErr != nil {
		return nil, openErr
	}
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return &controlBinding{Binding: b, d: d, initial: initial}, nil
}

func (d *controlDriver) markAdmitted() {
	d.mu.Lock()
	ch := d.admitted
	closeCh := ch != nil && !d.admittedClosed
	if closeCh {
		d.admittedClosed = true
	}
	d.mu.Unlock()
	if closeCh {
		close(ch)
	}
}

func (d *controlDriver) releaseCompact() {
	d.mu.Lock()
	ch := d.release
	closeCh := ch != nil && !d.releaseClosed
	if closeCh {
		d.releaseClosed = true
	}
	d.mu.Unlock()
	if closeCh {
		close(ch)
	}
}

func (b *controlBinding) CompactWritten(ctx context.Context, _ string, written chan<- struct{}) error {
	b.d.compactCalls.Add(1)
	if written != nil {
		close(written)
	}
	b.d.mu.Lock()
	release, compactErr := b.d.release, b.d.compactErr
	b.d.mu.Unlock()
	b.d.markAdmitted()
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if b.closed.Load() {
		return driver.ErrClosed
	}
	return compactErr
}

func (b *controlBinding) Stop(ctx context.Context) error {
	b.d.stopCalls.Add(1)
	b.d.releaseCompact()
	return b.Binding.Stop(ctx)
}

func (b *controlBinding) Commands(context.Context) ([]driver.Command, error) {
	b.d.commandsCalls.Add(1)
	return []driver.Command{{Name: "cmd", Source: "extension"}}, nil
}

func (b *controlBinding) Dequeue(context.Context) (driver.QueueSnapshot, error) {
	b.d.dequeues.Add(1)
	return driver.QueueSnapshot{}, nil
}

func (b *controlBinding) Close() error {
	b.closed.Store(true)
	b.d.releaseCompact()
	return b.Binding.Close()
}

func TestControlSlotRejectsDequeueDuringCompact(t *testing.T) {
	d := &controlDriver{
		Fake:     drivertest.New(drivertest.Config{Kind: "pi"}),
		admitted: make(chan struct{}),
		release:  make(chan struct{}),
	}
	// Run after the fixture has joined all writer operations, including any
	// withdrawal mistakenly deferred until compact completed.
	t.Cleanup(func() {
		calls := d.dequeues.Load()
		require.That(t, calls == 0, "native dequeue calls", calls)
	})
	f := newCatalogActor(t, d)
	h := f.h
	h.file = "" // address the catalog member without a file alias
	owner, err := h.s.backends.Writer(h.source)
	require.NoError(t, err)
	owner.Capabilities = driver.Capabilities{Compact: true, Dequeue: true}
	h.s.backends, err = driver.NewRegistry(owner)
	require.NoError(t, err)

	writer := h.routes.writer
	require.NoError(t, h.compactRoute(f.p, 1, proto.CompactParams{}))
	waitIndexedTitle(t, d.admitted, 3*time.Second, "compact never crossed the write barrier")
	held := h.routes.control
	require.That(t, held.phase == controlCompact && held.compact != nil)
	err = h.routeDequeue(f.p, 2)
	retained := h.routes.writer == writer && h.routes.control == held
	require.Thatf(t, errors.Is(err, driver.ErrBusy) && retained,
		"dequeue during compact: error=%v (want ErrBusy), compact retained=%t", err, retained)
	require.That(t, d.dequeues.Load() == 0, "native dequeue during compact")
	require.That(t, len(f.replies()) == 0, "reply before compact completed")

	d.releaseCompact()
	nextCodexPost(t, h)()
	replies := f.replies()
	result, ok := replies[1]
	require.That(t, ok && result == nil && len(replies) == 1, replies)
	require.That(t, h.routes.control.phase == controlIdle && h.routes.writer == writer)
}

func configureControlCapabilities(t *testing.T, h *handle, caps driver.Capabilities) {
	t.Helper()
	h.file = ""
	owner, err := h.s.backends.Writer(h.source)
	require.NoError(t, err)
	owner.Capabilities = caps
	h.s.backends, err = driver.NewRegistry(owner)
	require.NoError(t, err)
	h.routes.presentation = presentationCache{
		key: presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: h.routes.epoch},
	}
	h.routes.presentation.record(true, false, true)
}

func drainControlIdle(t *testing.T, h *handle) {
	t.Helper()
	for h.routes.control.phase != controlIdle || h.routes.stopping {
		nextCodexPost(t, h)()
	}
}

func TestCompactRejectsDuplicateWithoutPipeline(t *testing.T) {
	d := &controlDriver{
		Fake:     drivertest.New(drivertest.Config{Kind: "pi"}),
		admitted: make(chan struct{}),
		release:  make(chan struct{}),
	}
	f := newCatalogActor(t, d)
	h := f.h
	configureControlCapabilities(t, h, driver.Capabilities{
		Compact: true, CompactInstructions: true, Commands: true, Dequeue: true, Fork: true,
	})
	h.routes.live.state.Queue = &driver.QueueSnapshot{Steering: []string{"native"}}

	require.NoError(t, h.compactRoute(f.p, 1, proto.CompactParams{Instructions: "first"}))
	waitIndexedTitle(t, d.admitted, 3*time.Second, "compact did not cross write barrier")
	meta := h.meta()
	require.That(t, meta.Compacting && meta.Busy && meta.Status == proto.StatusWorking, meta)
	require.That(t, !meta.Actions.Compact && !meta.Actions.CompactInstructions && !meta.Actions.Commands && !meta.Actions.Dequeue && !meta.Actions.Fork, meta.Actions)

	for _, params := range []proto.CompactParams{{}, {Instructions: "second"}} {
		err := h.compactRoute(f.p, 2, params)
		require.That(t, errors.Is(err, driver.ErrBusy), "duplicate compact did not return busy:", err)
	}
	require.That(t, errors.Is(h.routeCommands(f.p, 3), driver.ErrBusy), "commands during compact did not return busy")
	require.That(t, errors.Is(h.routeDequeue(f.p, 4), driver.ErrBusy), "dequeue during compact did not return busy")
	forkErr := wireErr(h.forkRoute(f.p, 6, proto.SessionForkParams{Session: h.id, Entry: "u1"}))
	require.That(t, forkErr != nil && forkErr.Code == proto.CodeUnavailable && forkErr.Reason == proto.ForkChanged, forkErr)
	require.That(t, d.compactCalls.Load() == 1 && d.commandsCalls.Load() == 0 && d.dequeues.Load() == 0,
		d.compactCalls.Load(), d.commandsCalls.Load(), d.dequeues.Load())

	d.releaseCompact()
	drainControlIdle(t, h)
	replies := f.replies()
	require.That(t, len(replies) == 1 && replies[1] == nil, replies)
	require.That(t, h.routes.control.phase == controlIdle && d.compactCalls.Load() == 1, h.routes.control, d.compactCalls.Load())
	after := h.meta()
	require.That(t, !after.Compacting && !after.Busy && after.Actions.Compact && after.Actions.CompactInstructions, after)

	// A subsequent sequential compaction succeeds cleanly without lingering state.
	d.mu.Lock()
	d.admitted, d.release, d.admittedClosed, d.releaseClosed = nil, nil, false, false
	d.mu.Unlock()
	require.NoError(t, h.compactRoute(f.p, 5, proto.CompactParams{Instructions: "sequential"}))
	drainControlIdle(t, h)
	replies = f.replies()
	require.That(t, len(replies) == 1 && replies[5] == nil && d.compactCalls.Load() == 2, replies, d.compactCalls.Load())
	require.That(t, h.routes.control.phase == controlIdle)
}

func TestCompactRejectsColdAndNonLiveStatesWithoutStartingWriter(t *testing.T) {
	t.Run("cold_and_draft_without_writer", func(t *testing.T) {
		for _, draft := range []bool{false, true} {
			d := &controlDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
			f := newCatalogActor(t, d)
			h := f.h
			configureControlCapabilities(t, h, driver.Capabilities{
				Compact: true, CompactInstructions: true, Commands: true, Fork: true,
			})
			require.NoError(t, h.routes.writer.Close())
			h.routes.detachWriter()
			h.phase = proto.PhaseCold
			if draft {
				h.creation = &sessionCreation{op: "draft-op", creator: f.p}
			}
			opensBefore := d.openCalls.Load()

			meta := h.meta()
			require.That(t, !meta.Actions.Compact && !meta.Actions.CompactInstructions, draft, meta.Actions)
			errResp := wireErr(routeError(h.compactRoute(f.p, 1, proto.CompactParams{Instructions: "cold"})))
			wantReason := "writer_inactive"
			if draft {
				wantReason = "read_only"
			}
			require.That(t, errResp != nil && errResp.Code == proto.CodeUnavailable && errResp.Reason == wantReason, draft, errResp)
			require.That(t, d.openCalls.Load() == opensBefore && d.compactCalls.Load() == 0 && h.routes.writer == nil && h.routes.control.phase == controlIdle,
				draft, d.openCalls.Load(), d.compactCalls.Load(), h.routes.control)
		}
	})

	t.Run("starting_closing_unresolved_pending_and_unsupported", func(t *testing.T) {
		d := &controlDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
		f := newCatalogActor(t, d)
		h := f.h
		configureControlCapabilities(t, h, driver.Capabilities{Compact: true, CompactInstructions: true})
		opensBefore := d.openCalls.Load()

		// Writer starting returns busy.
		h.routes.opening = h.source
		require.That(t, !h.meta().Actions.Compact && errors.Is(h.compactRoute(f.p, 1, proto.CompactParams{}), driver.ErrBusy))
		h.routes.opening = ""

		// Writer closing returns unavailable (binding_closing).
		h.routes.cleanupFenced = true
		closingErr := wireErr(h.compactRoute(f.p, 2, proto.CompactParams{}))
		require.That(t, !h.meta().Actions.Compact && closingErr != nil && closingErr.Code == proto.CodeUnavailable && closingErr.Reason == "binding_closing", closingErr)
		h.routes.cleanupFenced = false

		// Unresolved delivery rejects safely with unavailable (reconciliation_required).
		h.routes.pending = []proto.OperationStatus{{OperationID: "u1", State: "unknown"}}
		unresolvedErr := wireErr(routeError(h.compactRoute(f.p, 3, proto.CompactParams{})))
		require.That(t, !h.meta().Actions.Compact && unresolvedErr != nil && unresolvedErr.Code == proto.CodeUnavailable && unresolvedErr.Reason == "reconciliation_required", unresolvedErr)
		h.routes.pending = nil

		// Pending ordinary message returns busy.
		queued := &routeInput{op: catalog.Operation{ID: "q1"}}
		require.That(t, h.routes.queue.reserve(queued))
		h.routes.queue.appendReserved(queued)
		require.That(t, !h.meta().Actions.Compact && errors.Is(h.compactRoute(f.p, 4, proto.CompactParams{}), driver.ErrBusy))
		h.routes.queue = InputQueue{}

		// Pending approval dialog returns busy.
		h.interaction.dialogs = map[string]*routeDialog{"d1": {}}
		require.That(t, !h.meta().Actions.Compact && errors.Is(h.compactRoute(f.p, 5, proto.CompactParams{}), driver.ErrBusy))
		h.interaction.dialogs = nil

		// Unsupported backend returns unavailable (read_only).
		configureControlCapabilities(t, h, driver.Capabilities{})
		unsupportedErr := wireErr(h.compactRoute(f.p, 6, proto.CompactParams{}))
		require.That(t, !h.meta().Actions.Compact && unsupportedErr != nil && unsupportedErr.Code == proto.CodeUnavailable && unsupportedErr.Reason == "read_only", unsupportedErr)

		require.That(t, d.openCalls.Load() == opensBefore && d.compactCalls.Load() == 0 && h.routes.control.phase == controlIdle,
			d.openCalls.Load(), d.compactCalls.Load(), h.routes.control)
	})
}

func TestCompactFailureAbortAndWriterExitReleaseControlState(t *testing.T) {
	for _, mode := range []string{"failure", "abort", "writer_exit"} {
		t.Run(mode, func(t *testing.T) {
			d := &controlDriver{
				Fake:     drivertest.New(drivertest.Config{Kind: "pi"}),
				admitted: make(chan struct{}),
				release:  make(chan struct{}),
			}
			if mode == "failure" || mode == "abort" {
				d.compactErr = errors.New("compact " + mode)
			}
			f := newCatalogActor(t, d)
			h := f.h
			configureControlCapabilities(t, h, driver.Capabilities{Compact: true, CompactInstructions: true})

			require.NoError(t, h.compactRoute(f.p, 1, proto.CompactParams{}))
			waitIndexedTitle(t, d.admitted, 3*time.Second, "compact did not cross write barrier")
			require.That(t, errors.Is(h.compactRoute(f.p, 2, proto.CompactParams{}), driver.ErrBusy), "duplicate compact accepted")

			switch mode {
			case "failure":
				d.releaseCompact()
				drainControlIdle(t, h)
			case "abort":
				h.abortRouteWriter(f.p, sessionCall{Frame: proto.Frame{ID: 3}})
				drainControlIdle(t, h)
				require.That(t, d.stopCalls.Load() == 1, "abort did not reach writer")
			case "writer_exit":
				require.NoError(t, h.routes.writer.Close())
				drainControlIdle(t, h)
			}

			replies := f.replies()
			require.That(t, replies[1] != nil && d.compactCalls.Load() == 1, replies, d.compactCalls.Load())
			require.That(t, h.routes.control.phase == controlIdle && !h.meta().Compacting && !h.meta().Busy, h.routes.control, h.meta())
			if mode != "writer_exit" {
				d.mu.Lock()
				d.admitted, d.release, d.admittedClosed, d.releaseClosed, d.compactErr = nil, nil, false, false, nil
				d.mu.Unlock()
				require.NoError(t, h.compactRoute(f.p, 4, proto.CompactParams{}))
				drainControlIdle(t, h)
				nextReplies := f.replies()
				require.That(t, nextReplies[4] == nil && d.compactCalls.Load() == 2 && h.routes.control.phase == controlIdle,
					nextReplies, d.compactCalls.Load())
			}
		})
	}
}

func TestNativeCompactionBlocksDuplicateCompact(t *testing.T) {
	d := &controlDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
	f := newCatalogActor(t, d)
	h := f.h
	configureControlCapabilities(t, h, driver.Capabilities{Compact: true, CompactInstructions: true})

	on := true
	h.routes.live.state.Compacting = &on
	meta := h.meta()
	require.That(t, meta.Compacting && !meta.Actions.Compact && !meta.Actions.CompactInstructions, meta)
	require.That(t, errors.Is(h.compactRoute(f.p, 1, proto.CompactParams{}), driver.ErrBusy), "compact allowed during native compaction")
	require.That(t, d.compactCalls.Load() == 0, "native compact called during active native compaction")

	off := false
	h.routes.live.state.Compacting = &off
	require.That(t, !h.meta().Compacting && h.meta().Actions.Compact, h.meta())
	require.NoError(t, h.compactRoute(f.p, 2, proto.CompactParams{}))
	drainControlIdle(t, h)
	replies := f.replies()
	require.That(t, len(replies) == 1 && replies[2] == nil && d.compactCalls.Load() == 1, replies, d.compactCalls.Load())
}

func TestResumedLiveWriterWithInitialStateCompactingBlocksCompact(t *testing.T) {
	d := &controlDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
	f := newCatalogActor(t, d)
	h := f.h
	configureControlCapabilities(t, h, driver.Capabilities{Compact: true, CompactInstructions: true, Commands: true})
	// Detach the initial writer, then resume via commands with InitialState.Compacting=true.
	require.NoError(t, h.routes.writer.Close())
	h.routes.detachWriter()
	h.phase = proto.PhaseCold

	on := true
	d.mu.Lock()
	d.initialState = &driver.StateUpdate{Compacting: &on}
	d.mu.Unlock()

	require.NoError(t, h.routeCommands(f.p, 1))
	for h.routes.control.phase != controlIdle || h.inflight > 0 {
		nextCodexPost(t, h)()
	}
	require.That(t, h.routes.writer != nil && h.phase == proto.PhaseLive, h.phase)
	h.routes.presentation = presentationCache{key: presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: h.routes.epoch}}
	h.routes.presentation.record(true, false, true)
	meta := h.meta()
	require.That(t, meta.Compacting && !meta.Actions.Compact && !meta.Actions.CompactInstructions, meta)
	require.That(t, errors.Is(h.compactRoute(f.p, 2, proto.CompactParams{Instructions: "live-busy"}), driver.ErrBusy), "compact allowed while resumed writer is natively compacting")
	require.That(t, d.compactCalls.Load() == 0, "native compact called despite InitialState.Compacting=true:", d.compactCalls.Load())

	// Once native compaction finishes, a subsequent compact succeeds cleanly.
	off := false
	h.routes.live.state.Compacting = &off
	require.That(t, !h.meta().Compacting && h.meta().Actions.Compact, h.meta())
	require.NoError(t, h.compactRoute(f.p, 3, proto.CompactParams{Instructions: "after-native"}))
	drainControlIdle(t, h)
	replies := f.replies()
	require.That(t, replies[3] == nil && d.compactCalls.Load() == 1, replies, d.compactCalls.Load())
}

func TestControlBindingConcurrentStopAndClose(t *testing.T) {
	ctx := t.Context()
	for range 128 {
		d := &controlDriver{
			Fake:    drivertest.New(drivertest.Config{Kind: "pi"}),
			release: make(chan struct{}),
		}
		b, err := d.Open(ctx, driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
		require.NoError(t, err)
		cb := b.(*controlBinding)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			_ = cb.Stop(ctx)
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = cb.Close()
		}()
		go func() {
			defer wg.Done()
			<-start
			d.releaseCompact()
		}()
		close(start)
		wg.Wait()
	}
}
