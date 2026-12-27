// Package store provides strictly read-only cold discovery and history access
// for Antigravity CLI native SQLite conversation databases. It never creates,
// modifies, or deletes native databases or WAL/SHM sidecar files, and never
// starts a writer process.
package store

import "unicode/utf8"

type wireType uint8

const (
	wireVarint  wireType = 0
	wireFixed64 wireType = 1
	wireBytes   wireType = 2
	wireFixed32 wireType = 5
)

type wireField struct {
	num   uint32
	typ   wireType
	bytes []byte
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
			_, b, ok = readVarint(rest)
			if !ok {
				return
			}
		case wireFixed64:
			if len(rest) < 8 {
				return
			}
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
			b = rest[4:]
		default:
			return
		}
		if !fn(f) {
			return
		}
	}
}

func (m msg) bytes(num uint32) ([]byte, bool) {
	var found wireField
	m.each(func(f wireField) bool {
		if f.num == num {
			found = f
			return false
		}
		return true
	})
	return found.bytes, found.typ == wireBytes
}

func (m msg) sub(num uint32) (msg, bool) {
	b, ok := m.bytes(num)
	return msg(b), ok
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

func (m msg) text(num uint32) string {
	b, ok := m.bytes(num)
	if !ok || !utf8.Valid(b) {
		return ""
	}
	return string(b)
}
