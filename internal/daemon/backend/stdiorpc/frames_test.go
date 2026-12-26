package stdiorpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestQueuePopZeroesBackingSlotsAndCompacts(t *testing.T) {
	t.Parallel()
	type item struct{ data []byte }
	var q Queue[item]
	for i := range 3 {
		b := bytes.Repeat([]byte{byte('a' + i)}, 16)
		q.Push(item{data: b}, len(b))
	}
	backing := q.items[:cap(q.items)]
	for range 3 {
		v := q.Pop(16, 64)
		if len(v.data) != 16 {
			t.Fatalf("popped len=%d, want 16", len(v.data))
		}
	}
	if q.Len() != 0 || q.Bytes() != 0 {
		t.Fatalf("queue not empty: len=%d bytes=%d", q.Len(), q.Bytes())
	}
	for i := range 3 {
		if backing[i].data != nil {
			t.Fatalf("backing slot %d was not zeroed after Pop", i)
		}
	}

	// Exceeding shrinkThreshold compacts backing storage back to nil on drain.
	for i := range 100 {
		q.Push(item{data: []byte{byte(i)}}, 1)
	}
	for range 100 {
		q.Pop(1, 64)
	}
	if q.Cap() > 64 {
		t.Fatalf("queue cap=%d did not shrink after drain", q.Cap())
	}
}

func TestFrameScannerAndIDKey(t *testing.T) {
	t.Parallel()
	errEOF := errors.New("eof")
	in := strings.NewReader("{\"a\":1}\r\n{\"b\":2}\n")
	s := FrameScanner(in, 1024, true, errEOF)
	var got []string
	for s.Scan() {
		got = append(got, s.Text())
	}
	if s.Err() != nil {
		t.Fatalf("unexpected scan err: %v", s.Err())
	}
	if len(got) != 2 || got[0] != `{"a":1}` || got[1] != `{"b":2}` {
		t.Fatalf("got frames %q", got)
	}

	s2 := FrameScanner(strings.NewReader(`{"unterminated":true}`), 1024, true, errEOF)
	if s2.Scan() || !errors.Is(s2.Err(), errEOF) {
		t.Fatalf("expected errEOF on unterminated frame, got err=%v", s2.Err())
	}

	if k, ok := IDKey(json.RawMessage(`"abc"`)); !ok || k != "s:abc" {
		t.Fatalf("IDKey(string) = %q, %v", k, ok)
	}
	if k, ok := IDKey(json.RawMessage(`42`)); !ok || k != "i:42" {
		t.Fatalf("IDKey(int) = %q, %v", k, ok)
	}
	if _, ok := IDKey(json.RawMessage(`null`)); ok {
		t.Fatal("IDKey(null) unexpectedly succeeded")
	}
}
