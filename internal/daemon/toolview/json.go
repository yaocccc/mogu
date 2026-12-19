package toolview

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// Keep the original slices for native usage and child descriptors. Parsing once
// also makes addressing an element independent of its siblings' payload sizes.
type node struct {
	obj    map[string]*node
	list   []*node
	scalar any
	raw    json.RawMessage
	hidden bool     // native recording reference, unavailable to display paths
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

const maxInput = 2 << 20

var errJSON = errors.New("invalid or oversized tool view JSON")

type reader struct {
	*json.Decoder
	raw       []byte
	remaining int
}

func parse(raw []byte, limit, nodes int) (*node, error) {
	return parseBudget(raw, limit, &nodes)
}

// A replay can contain many candidate JSON lines. Charge even unsuccessful
// parses to the same budget rather than starting a fresh one per line.
func parseBudget(raw []byte, limit int, nodes *int) (*node, error) {
	if len(raw) > limit || *nodes <= 0 || !utf8.Valid(raw) {
		return nil, errJSON
	}
	r := reader{json.NewDecoder(bytes.NewReader(raw)), raw, *nodes}
	r.UseNumber()
	n, err := r.read(0)
	*nodes = r.remaining
	if err != nil {
		return nil, err
	}
	if _, err := r.Token(); err != io.EOF {
		return nil, errJSON
	}
	return n, nil
}

func (r *reader) read(depth int) (*node, error) {
	if r.remaining == 0 || depth > 64 {
		return nil, errJSON
	}
	r.remaining--
	start := r.InputOffset()
	v, err := r.Token()
	if err != nil {
		return nil, errJSON
	}
	n := &node{}
	switch v {
	case json.Delim('{'):
		n.obj = make(map[string]*node)
		for r.More() {
			k, err := r.Token()
			key, ok := k.(string)
			if err != nil || !ok || n.obj[key] != nil {
				return nil, errJSON
			}
			child, err := r.read(depth + 1)
			if err != nil {
				return nil, err
			}
			n.obj[key] = child
		}
	case json.Delim('['):
		n.list = []*node{}
		for r.More() {
			child, err := r.read(depth + 1)
			if err != nil {
				return nil, err
			}
			n.list = append(n.list, child)
		}
	default:
		n.scalar = v
	}
	if n.obj != nil || n.list != nil {
		if _, err := r.Token(); err != nil {
			return nil, errJSON
		}
	}
	n.raw = bytes.TrimLeft(r.raw[start:r.InputOffset()], " \n\t\r,:")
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
