package handoff

import (
	"crypto/hmac"
	"crypto/sha256"
	"unicode/utf8"
)

// Position scopes a native position to one operation and native identity.
type Position struct{ Operation, Target, Cursor string }

func (p Position) valid() bool { return p.Operation != "" && p.Target != "" && p.Cursor != "" }

type Mapping struct {
	Position
	MessageID           string
	PrefixBytes         int
	PrefixMAC, InputMAC [sha256.Size]byte
}

// Digest must be a private per-store HMAC-SHA256 (e.g. catalog.Store.Digest).
type Digest func([]byte) []byte

func sum(d Digest, domain, s string) ([sha256.Size]byte, error) {
	var a [sha256.Size]byte
	if d == nil {
		return a, ErrEvidence
	}
	b := d([]byte(domain + "\x00" + s))
	if len(b) != len(a) {
		return a, ErrEvidence
	}
	copy(a[:], b)
	return a, nil
}

// Compose is for nonempty handoffs. Persist the returned mapping before sending.
func Compose(p Plan, input string, pos Position, d Digest) (string, Mapping, error) {
	if !pos.valid() || p.Prefix == "" || !utf8.ValidString(input) || !utf8.ValidString(p.Prefix) {
		return "", Mapping{}, ErrEvidence
	}
	pre, e := sum(d, "prefix", p.Prefix)
	if e != nil {
		return "", Mapping{}, e
	}
	in, e := sum(d, "input", input)
	if e != nil {
		return "", Mapping{}, e
	}
	return p.Prefix + input, Mapping{Position: pos, PrefixBytes: len(p.Prefix), PrefixMAC: pre, InputMAC: in}, nil
}

// Strip returns unmodified ordinary input only when no handoff was registered.
// For a mapped item any mismatch returns no displayable text, including on partial streams.
func Strip(body string, pos Position, id string, m *Mapping, d Digest) (string, error) {
	if m == nil {
		return body, nil
	}
	if !pos.valid() || m.Position != pos || id == "" || m.MessageID != id || m.PrefixBytes <= 0 || m.PrefixBytes > len(body) {
		return "", ErrEvidence
	}
	p, in := body[:m.PrefixBytes], body[m.PrefixBytes:]
	a, e := sum(d, "prefix", p)
	if e != nil {
		return "", e
	}
	b, e := sum(d, "input", in)
	if e != nil || !hmac.Equal(m.PrefixMAC[:], a[:]) || !hmac.Equal(m.InputMAC[:], b[:]) {
		return "", ErrEvidence
	}
	return in, nil
}
