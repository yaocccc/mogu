package stdiorpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strconv"
)

// FrameScanner reads newline-delimited JSON frames up to maxFrame bytes,
// scanning each unread byte only once across buffer growths.
func FrameScanner(r io.Reader, maxFrame int, stripCR bool, eofErr error) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), maxFrame)
	scanned := 0
	s.Split(func(data []byte, eof bool) (int, []byte, error) {
		if i := bytes.IndexByte(data[scanned:], '\n'); i >= 0 {
			i += scanned
			scanned = 0
			line := data[:i]
			if stripCR && len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			return i + 1, line, nil
		}
		if eof && len(data) > 0 {
			return 0, nil, eofErr
		}
		scanned = len(data)
		return 0, nil, nil
	})
	return s
}

// IDKey normalizes a JSON-RPC string or integer request ID into a map key.
func IDKey(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || len(raw) > 514 || string(raw) == "null" {
		return "", false
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil || s == "" {
			return "", false
		}
		return "s:" + s, true
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return "", false
	}
	return "i:" + strconv.FormatInt(n, 10), true
}

// Queue is a bounded FIFO slice queue tracking payload bytes and compacting
// backing storage as items drain.
type Queue[T any] struct {
	items []T
	head  int
	bytes int
}

func (q *Queue[T]) Len() int   { return len(q.items) - q.head }
func (q *Queue[T]) Cap() int   { return cap(q.items) }
func (q *Queue[T]) Bytes() int { return q.bytes }

func (q *Queue[T]) Push(v T, size int) {
	q.items = append(q.items, v)
	q.bytes += size
}

func (q *Queue[T]) Peek() T { return q.items[q.head] }

func (q *Queue[T]) PeekLast() (T, bool) {
	if q.head >= len(q.items) {
		var zero T
		return zero, false
	}
	return q.items[len(q.items)-1], true
}

func (q *Queue[T]) ReplaceLast(v T, oldSize, newSize int) {
	q.items[len(q.items)-1] = v
	q.bytes += newSize - oldSize
}

func (q *Queue[T]) Pop(size int, shrinkThreshold int) T {
	var zero T
	v := q.items[q.head]
	q.items[q.head] = zero
	q.head++
	q.bytes -= size
	if q.head == len(q.items) {
		if cap(q.items) > shrinkThreshold {
			q.items = nil
		} else {
			q.items = q.items[:0]
		}
		q.head = 0
	} else if q.head >= cap(q.items)/2 {
		n := copy(q.items, q.items[q.head:])
		clear(q.items[n:])
		q.items, q.head = q.items[:n], 0
	}
	return v
}

func (q *Queue[T]) Clear() {
	clear(q.items)
	q.items, q.head, q.bytes = nil, 0, 0
}
