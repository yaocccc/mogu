package toolview

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// Keep the original slices for native usage extraction. Parsing once also
// makes addressing an element independent of its siblings' payload sizes.
type node struct {
	obj    map[string]*node
	list   []*node
	scalar any
	raw    json.RawMessage
	path   []string // split once, only on compiled path literals
}

func (n *node) get(key string) *node {
	if n == nil {
		return nil
	}
	return n.obj[key]
}
func (n *node) items() []*node {
	if n == nil {
		return nil
	}
	return n.list
}
func (n *node) str() string {
	if n == nil {
		return ""
	}
	s, _ := n.scalar.(string)
	return s
}
func (n *node) flag(key string) bool {
	v := n.get(key)
	return v != nil && v.scalar == true
}
func (n *node) integer() (int64, bool) {
	if n == nil {
		return 0, false
	}
	v, ok := n.scalar.(json.Number)
	if !ok || len(v) > 20 {
		return 0, false
	}
	i, err := v.Int64()
	return i, err == nil
}

const (
	maxInput  = 2 << 20
	slabChunk = 64
)

var (
	errJSON   = errors.New("invalid or oversized tool view JSON")
	emptyList = []*node{}
)

type reader struct {
	raw       []byte
	pos       int
	remaining int
	slab      []node
}

func (r *reader) allocNode() *node {
	if len(r.slab) == 0 {
		size := slabChunk
		if r.slab == nil {
			// Avoid over-allocating on tiny inputs while capping whitespace-padded ones.
			size = min(max(len(r.raw)/24, 1), slabChunk)
		}
		r.slab = make([]node, min(size, r.remaining+1))
	}
	n := &r.slab[0]
	r.slab = r.slab[1:]
	return n
}

func parse(raw []byte, limit, nodes int) (*node, error) {
	if len(raw) > limit || nodes <= 0 || !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, errJSON
	}
	r := reader{raw: raw, remaining: nodes}
	n, err := r.read(0)
	if err != nil {
		return nil, err
	}
	r.skipSpace()
	if r.pos != len(r.raw) {
		return nil, errJSON
	}
	return n, nil
}

func (r *reader) skipSpace() {
	for r.pos < len(r.raw) {
		switch r.raw[r.pos] {
		case ' ', '\t', '\n', '\r':
			r.pos++
		default:
			return
		}
	}
}

func (r *reader) readString() (string, bool) {
	if r.pos >= len(r.raw) || r.raw[r.pos] != '"' {
		return "", false
	}
	start := r.pos
	r.pos++
	hasEscape := false
	for r.pos < len(r.raw) {
		c := r.raw[r.pos]
		if c == '"' {
			r.pos++
			if !hasEscape {
				return string(r.raw[start+1 : r.pos-1]), true
			}
			var s string
			if json.Unmarshal(r.raw[start:r.pos], &s) != nil {
				return "", false
			}
			return s, true
		}
		if c == '\\' {
			hasEscape = true
			r.pos += 2
			continue
		}
		r.pos++
	}
	return "", false
}

func (r *reader) read(depth int) (*node, error) {
	if r.remaining == 0 || depth > 64 {
		return nil, errJSON
	}
	r.remaining--
	r.skipSpace()
	if r.pos >= len(r.raw) {
		return nil, errJSON
	}
	start := r.pos
	n := r.allocNode()
	switch r.raw[r.pos] {
	case '{':
		r.pos++
		n.obj = make(map[string]*node)
		r.skipSpace()
		if r.pos < len(r.raw) && r.raw[r.pos] == '}' {
			r.pos++
		} else {
			for {
				r.skipSpace()
				key, ok := r.readString()
				if !ok || n.obj[key] != nil {
					return nil, errJSON
				}
				r.skipSpace()
				if r.pos >= len(r.raw) || r.raw[r.pos] != ':' {
					return nil, errJSON
				}
				r.pos++
				child, err := r.read(depth + 1)
				if err != nil {
					return nil, err
				}
				n.obj[key] = child
				r.skipSpace()
				if r.pos >= len(r.raw) {
					return nil, errJSON
				}
				if r.raw[r.pos] == '}' {
					r.pos++
					break
				}
				if r.raw[r.pos] != ',' {
					return nil, errJSON
				}
				r.pos++
			}
		}
	case '[':
		r.pos++
		n.list = emptyList
		r.skipSpace()
		if r.pos < len(r.raw) && r.raw[r.pos] == ']' {
			r.pos++
		} else {
			for {
				child, err := r.read(depth + 1)
				if err != nil {
					return nil, err
				}
				n.list = append(n.list, child)
				r.skipSpace()
				if r.pos >= len(r.raw) {
					return nil, errJSON
				}
				if r.raw[r.pos] == ']' {
					r.pos++
					break
				}
				if r.raw[r.pos] != ',' {
					return nil, errJSON
				}
				r.pos++
			}
		}
	case '"':
		s, ok := r.readString()
		if !ok {
			return nil, errJSON
		}
		n.scalar = s
	case 't':
		if r.pos+4 > len(r.raw) {
			return nil, errJSON
		}
		r.pos += 4
		n.scalar = true
	case 'f':
		if r.pos+5 > len(r.raw) {
			return nil, errJSON
		}
		r.pos += 5
		n.scalar = false
	case 'n':
		if r.pos+4 > len(r.raw) {
			return nil, errJSON
		}
		r.pos += 4
	default:
		for r.pos < len(r.raw) {
			switch r.raw[r.pos] {
			case ' ', '\t', '\n', '\r', ',', '}', ']':
				goto numDone
			}
			r.pos++
		}
	numDone:
		if r.pos == start {
			return nil, errJSON
		}
		n.scalar = json.Number(r.raw[start:r.pos])
	}
	n.raw = r.raw[start:r.pos]
	return n, nil
}

// The empty first component denotes a relative path. A lone dot addresses
// the current element itself (including a scalar in a list).
func splitPath(s string) []string {
	if s == "." {
		return []string{""}
	}
	return strings.Split(s, ".")
}
