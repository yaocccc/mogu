package daemon

import (
	"slices"
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

const (
	maxQueuedInputs   = 8
	sessionQueueBytes = 16 << 20
	serverQueueBytes  = 64 << 20
)

// InputQueue belongs to one session actor. Only the server-wide byte
// counter is shared. Reservations count against both byte budgets even
// while a requeue is waiting for ledger readback, but are not visible yet.
type InputQueue struct {
	waiting []*routeInput
	bytes   int64
	global  *atomic.Int64
}

func (q *InputQueue) len() int { return len(q.waiting) }

func (q *InputQueue) fits(count int, bytes int64) bool {
	return len(q.waiting)+count <= maxQueuedInputs && q.bytes+bytes <= sessionQueueBytes
}

// Presentation only: a real submission must reserve its full size.
func (q *InputQueue) hasRoom() bool {
	return q.hasRoomWithHeadroom(0, 0)
}

func (q *InputQueue) hasRoomWithHeadroom(extraCount int, extraBytes int64) bool {
	return q.fits(1+extraCount, 1+extraBytes) && q.global.Load() < serverQueueBytes
}

// A successful reservation ends in appendReserved, restoreReserved or
// release. Teardown also covers a readback that never completed.
func (q *InputQueue) reserve(j *routeInput) bool {
	return q.reserveWithHeadroom(j, 0, 0)
}

// reserveWithHeadroom charges j while preserving session-level capacity for a
// queued head that is still in preflight and may need to return to the queue.
func (q *InputQueue) reserveWithHeadroom(j *routeInput, extraCount int, extraBytes int64) bool {
	if !q.fits(1+extraCount, j.bytes+extraBytes) {
		return false
	}
	if q.global.Add(j.bytes) > serverQueueBytes {
		q.global.Add(-j.bytes)
		return false
	}
	q.bytes += j.bytes
	return true
}

func (q *InputQueue) release(j *routeInput) {
	q.bytes -= j.bytes
	q.global.Add(-j.bytes)
}

func (q *InputQueue) appendReserved(j *routeInput) {
	q.waiting = append(q.waiting, j)
}

// Restore the original head ahead of inputs admitted during preflight.
func (q *InputQueue) restoreReserved(j *routeInput) {
	q.waiting = slices.Insert(q.waiting, 0, j)
}

func (q *InputQueue) head() *routeInput { return q.waiting[0] }

func (q *InputQueue) find(id string) *routeInput {
	for _, j := range q.waiting {
		if j.op.ID == id {
			return j
		}
	}
	return nil
}

// Remove a known input only after cancellation is confirmed or dispatch starts.
func (q *InputQueue) remove(j *routeInput) bool {
	i := slices.Index(q.waiting, j)
	if i < 0 {
		return false
	}
	q.waiting = slices.Delete(q.waiting, i, i+1)
	q.release(j)
	return true
}

func (q *InputQueue) pop() *routeInput {
	j := q.head()
	q.remove(j)
	return j
}

func (q *InputQueue) teardown() {
	if q.bytes > 0 {
		q.global.Add(-q.bytes)
	}
	q.waiting, q.bytes = nil, 0
}

// A batch is already charged globally. Snapshot operations and size before
// the destination can start dispatching or changing the inputs.
type inputBatch struct {
	inputs []*routeInput
	ops    []catalog.Operation
	bytes  int64
}

// Ignore other senders, but stop at this sender's first different backend.
func (q *InputQueue) batchFor(first *routeInput) inputBatch {
	var b inputBatch
	for _, j := range q.waiting {
		if j.sender != first.sender {
			continue
		}
		if j.route.BackendID != first.route.BackendID {
			break
		}
		b.inputs = append(b.inputs, j)
		b.ops = append(b.ops, j.op)
		b.bytes += j.bytes
	}
	return b
}

// Only after destination admission and a successful ledger redirect.
func (q *InputQueue) adopt(b inputBatch) {
	q.waiting = append(q.waiting, b.inputs...)
	q.bytes += b.bytes
}

// The destination now owns the inputs. Compare pointers only.
func (q *InputQueue) detach(b inputBatch) {
	q.waiting = slices.DeleteFunc(q.waiting, func(j *routeInput) bool { return slices.Contains(b.inputs, j) })
	q.bytes -= b.bytes
}

// Publish only a small display excerpt to session subscribers. Keep original
// inputs and attachments out of operation receipts and the durable catalog.
func (q *InputQueue) previews(prev map[string]proto.QueuedPreview) map[string]proto.QueuedPreview {
	queue := q.waiting
	if len(queue) == 0 {
		return nil
	}
	// Queued bodies are immutable per operation ID. A streaming update
	// usually has the same members and can share the published map.
	if len(prev) == len(queue) && !slices.ContainsFunc(queue, func(j *routeInput) bool {
		_, ok := prev[j.op.ID]
		return !ok
	}) {
		return prev
	}
	out := make(map[string]proto.QueuedPreview, len(queue))
	for _, j := range queue {
		if v, ok := prev[j.op.ID]; ok {
			out[j.op.ID] = v
			continue
		}
		text := j.v.Text
		n := 0
		for i := range text {
			if n == 256 {
				text = text[:i] + "…"
				break
			}
			n++
		}
		out[j.op.ID] = proto.QueuedPreview{Text: text, ImageCount: len(j.v.Images)}
	}
	return out
}
