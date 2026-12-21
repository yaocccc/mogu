package daemon

import (
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func enqueueInputs(t testing.TB, q *InputQueue, inputs ...*routeInput) {
	t.Helper()
	for _, j := range inputs {
		require.That(t, q.reserve(j), "queue reservation failed", j.op.ID)
		q.appendReserved(j)
	}
}

func TestInputQueueLimits(t *testing.T) {
	var global atomic.Int64
	q := InputQueue{global: &global}
	one := &routeInput{bytes: 1}
	for range maxQueuedInputs {
		enqueueInputs(t, &q, &routeInput{bytes: 1})
	}
	require.That(t, !q.hasRoom() && !q.reserve(one) && global.Load() == maxQueuedInputs)
	q.teardown()

	enqueueInputs(t, &q, &routeInput{bytes: sessionQueueBytes - 1})
	require.That(t, q.hasRoom() && !q.reserve(&routeInput{bytes: 2}))
	enqueueInputs(t, &q, one)
	require.That(t, !q.hasRoom() && !q.reserve(one) && global.Load() == sessionQueueBytes)
	q.teardown()
	require.That(t, global.Load() == 0)

	global.Store(serverQueueBytes - 1) // other actors
	require.That(t, q.hasRoom() && !q.reserve(&routeInput{bytes: 2}))
	require.That(t, q.bytes == 0 && global.Load() == serverQueueBytes-1)
	enqueueInputs(t, &q, one)
	require.That(t, !q.hasRoom() && !q.reserve(one) && global.Load() == serverQueueBytes)
	q.teardown()
	require.That(t, global.Load() == serverQueueBytes-1)
}

func TestInputQueueRegistrationRollback(t *testing.T) {
	h, active := codexDisplayAttempt(t, "active")
	q := &h.routes.queue
	j := &routeInput{op: active, bytes: 5}
	var reply any
	j.reply = func(v any, err error) { require.NoError(t, err); reply = v }
	err := h.registerInput(t.Context(), j, []byte("different"))
	require.That(t, errors.Is(err, catalog.ErrConflict) && reply == nil, err)
	require.That(t, q.len() == 0 && q.bytes == 0 && h.s.queueMemory.Load() == 0)
	require.NoError(t, h.registerInput(t.Context(), j, []byte("once")))
	require.That(t, reply == statusOf(active) && q.len() == 0 && q.bytes == 0 && h.s.queueMemory.Load() == 0, reply)
}

func TestInputQueueReadbackAtLimit(t *testing.T) {
	h, active := codexDisplayAttempt(t, "active")
	q := &h.routes.queue
	row := catalog.Operation{ID: "head", LogicalID: active.LogicalID, State: "queued"}
	head := &routeInput{op: row, bytes: 2}
	tail := &routeInput{op: catalog.Operation{ID: "tail"}, bytes: 1}
	h.routes.sending = head
	enqueueInputs(t, q, tail)
	h.s.queueMemory.Store(serverQueueBytes - 1)
	// A permit readback must reacquire memory, even for a previously queued head.
	require.That(t, !h.restoreReadback(head, row, false))
	require.That(t, h.routes.sending == head && q.len() == 1 && q.head() == tail && q.bytes == 1 && h.s.queueMemory.Load() == serverQueueBytes-1)

	// A requeue readback already owns its memory. No second reservation is needed.
	h.s.queueMemory.Add(-1)
	require.That(t, q.reserve(head) && !q.hasRoom() && q.len() == 1)
	require.That(t, h.restoreReadback(head, row, true))
	require.That(t, h.routes.sending == nil && h.routes.paused && q.bytes == 3 && h.s.queueMemory.Load() == serverQueueBytes)
	require.That(t, q.pop() == head && q.pop() == tail && h.s.queueMemory.Load() == serverQueueBytes-3)
}

func TestInputQueueTransferAlreadyCharged(t *testing.T) {
	var global atomic.Int64
	src, dst := InputQueue{global: &global}, InputQueue{global: &global}
	sender := &peer{}
	input := func(id, backend string, size int64) *routeInput {
		return &routeInput{sender: sender, op: catalog.Operation{ID: id}, route: proto.ModelRoute{BackendID: backend}, bytes: size}
	}
	a, b := input("a", "dst", 2), input("b", "dst", 3)
	other := input("other", "src", 4)
	other.sender = &peer{}
	stop, later := input("stop", "src", 5), input("later", "dst", 6)
	existing := input("existing", "dst", sessionQueueBytes-5)
	enqueueInputs(t, &src, a, other, b, stop, later)
	enqueueInputs(t, &dst, existing)
	global.Store(serverQueueBytes) // no room for a second charge
	batch := src.batchFor(input("first", "dst", 1))
	require.That(t, slices.Equal(batch.inputs, []*routeInput{a, b}) && slices.Equal(batch.ops, []catalog.Operation{a.op, b.op}))
	require.That(t, dst.fits(len(batch.ops), batch.bytes))
	dst.adopt(batch)
	require.That(t, dst.bytes == sessionQueueBytes && global.Load() == serverQueueBytes)
	// The destination may pump and mutate an input before the source resumes.
	require.That(t, dst.pop() == existing && dst.pop() == a)
	a.op.ID, a.bytes = "changed", 100
	src.detach(batch)
	require.That(t, batch.ops[0].ID == "a" && slices.Equal(src.waiting, []*routeInput{other, stop, later}) && src.bytes == 15)
	require.That(t, dst.head() == b && dst.bytes == 3 && global.Load() == serverQueueBytes-existing.bytes-2)
	src.teardown()
	dst.teardown()
	require.That(t, global.Load() == serverQueueBytes-sessionQueueBytes-15)
}
