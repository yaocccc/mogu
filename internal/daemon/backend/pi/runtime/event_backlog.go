package runtime

const (
	eventQueueBytes = 16 * 1024 * 1024
	eventQueueLimit = 1024
	// Covers queue slots, retained slice/string headers and growth overhead even
	// for empty events; tiny frames cannot bypass the memory bound by count.
	backlogEventOverhead = 256
)

type backlogItem[T any] struct {
	value T
	bytes int
}

// eventBacklog is the local client's owner-synchronized FIFO.
type eventBacklog[T any] struct {
	items              []backlogItem[T]
	head, count, bytes int
}

func (q *eventBacklog[T]) append(value T, payloadBytes int) {
	capacity := len(q.items)
	if q.count == capacity {
		items := make([]backlogItem[T], max(1, 2*capacity))
		n := copy(items, q.items[q.head:])
		copy(items[n:], q.items[:q.head])
		q.items, q.head = items, 0
	}
	q.items[(q.head+q.count)%len(q.items)] = backlogItem[T]{value: value, bytes: payloadBytes}
	q.count++
	q.bytes += payloadBytes + (len(q.items)-capacity)*backlogEventOverhead
}

func (q *eventBacklog[T]) first() T { return q.items[q.head].value }

func (q *eventBacklog[T]) remove() {
	q.bytes -= q.items[q.head].bytes
	q.items[q.head] = backlogItem[T]{}
	q.count--
	if q.count == 0 {
		q.items, q.head, q.bytes = nil, 0, 0
	} else {
		q.head = (q.head + 1) % len(q.items)
	}
}
