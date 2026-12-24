// Package store provides strictly read-only cold discovery and history access
// for Antigravity CLI native SQLite conversation databases. It never creates,
// modifies, or deletes native databases or WAL/SHM sidecar files, and never
// starts a writer process.
package store

import (
	"encoding/binary"
	"unicode/utf8"
)

type wireType uint8

const (
	wireVarint  wireType = 0
	wireFixed64 wireType = 1
	wireBytes   wireType = 2
	wireFixed32 wireType = 5
)

type wireField struct {
	num     uint32
	typ     wireType
	varint  uint64
	fixed64 uint64
	fixed32 uint32
	bytes   []byte
}

// msg is a lenient schema-less protobuf message view.
type msg []byte

func readVarint(b []byte) (uint64, []byte, bool) {
	var out uint64
	for shift := uint(0); shift < 64; shift += 7 {
		if len(b) == 0 {
			return 0, nil, false
		}
		v := b[0]
		b = b[1:]
		out |= uint64(v&0x7f) << shift
		if v&0x80 == 0 {
			return out, b, true
		}
	}
	return 0, nil, false
}

func (m msg) each(fn func(wireField) bool) {
	b := []byte(m)
	for len(b) > 0 {
		key, rest, ok := readVarint(b)
		if !ok {
			return
		}
		num := key >> 3
		if num == 0 || num > 0x1fffffff {
			return
		}
		f := wireField{num: uint32(num), typ: wireType(key & 7)}
		switch f.typ {
		case wireVarint:
			f.varint, b, ok = readVarint(rest)
			if !ok {
				return
			}
		case wireFixed64:
			if len(rest) < 8 {
				return
			}
			f.fixed64 = binary.LittleEndian.Uint64(rest[:8])
			b = rest[8:]
		case wireBytes:
			n, afterLen, ok := readVarint(rest)
			if !ok || n > uint64(len(afterLen)) {
				return
			}
			f.bytes = afterLen[:n]
			b = afterLen[n:]
		case wireFixed32:
			if len(rest) < 4 {
				return
			}
			f.fixed32 = binary.LittleEndian.Uint32(rest[:4])
			b = rest[4:]
		default:
			return
		}
		if !fn(f) {
			return
		}
	}
}

func (m msg) first(num uint32) (wireField, bool) {
	var found wireField
	ok := false
	m.each(func(f wireField) bool {
		if f.num == num {
			found, ok = f, true
			return false
		}
		return true
	})
	return found, ok
}

func (m msg) bytes(num uint32) ([]byte, bool) {
	f, ok := m.first(num)
	if !ok || f.typ != wireBytes {
		return nil, false
	}
	return f.bytes, true
}

func (m msg) sub(num uint32) (msg, bool) {
	b, ok := m.bytes(num)
	if !ok {
		return nil, false
	}
	return msg(b), true
}

func (m msg) path(nums ...uint32) (msg, bool) {
	cur := m
	for _, n := range nums {
		var ok bool
		cur, ok = cur.sub(n)
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func (m msg) subs(num uint32) []msg {
	var out []msg
	m.each(func(f wireField) bool {
		if f.num == num && f.typ == wireBytes {
			out = append(out, msg(f.bytes))
		}
		return true
	})
	return out
}

func (m msg) str(num uint32) (string, bool) {
	b, ok := m.bytes(num)
	if !ok || !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}

func (m msg) text(num uint32) string {
	s, ok := m.str(num)
	if !ok {
		return ""
	}
	return s
}

func (m msg) uint(num uint32) (uint64, bool) {
	f, ok := m.first(num)
	if !ok {
		return 0, false
	}
	switch f.typ {
	case wireVarint:
		return f.varint, true
	case wireFixed64:
		return f.fixed64, true
	case wireFixed32:
		return uint64(f.fixed32), true
	default:
		return 0, false
	}
}

func (m msg) int(num uint32) (int64, bool) {
	v, ok := m.uint(num)
	return int64(v), ok
}

// timestampMS decodes google.protobuf.Timestamp (seconds=1, nanos=2) to ms.
func (m msg) timestampMS() (int64, bool) {
	secs, ok := m.int(1)
	if !ok || secs <= 0 {
		return 0, false
	}
	nanos, _ := m.int(2)
	return secs*1000 + nanos/1_000_000, true
}
