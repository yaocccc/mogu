package pirpc

import (
	"bytes"
	"encoding/json"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// encoding/json silently replaces invalid UTF-8 and unpaired UTF-16 escapes
// with U+FFFD. Never return substituted text as evidence of a withdrawal.
func validQueueEncoding(raw []byte) bool {
	if !json.Valid(raw) || !utf8.Valid(raw) {
		return false
	}
	escape := func(p []byte) rune {
		if len(p) < 6 || p[0] != '\\' || p[1] != 'u' {
			return -1
		}
		v, _ := strconv.ParseUint(string(p[2:6]), 16, 16)
		return rune(v)
	}
	for {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 {
			return true
		}
		raw = raw[i:]
		if r := escape(raw); utf16.IsSurrogate(r) {
			if utf16.DecodeRune(r, escape(raw[6:])) == utf8.RuneError {
				return false
			}
			raw = raw[12:]
		} else {
			raw = raw[2:] // skip the escaped character, including a literal backslash
		}
	}
}

// The reply is the only record of what was withdrawn. A struct with []string
// would silently accept duplicate keys, case aliases and null elements.
func DequeueReceipt(raw json.RawMessage) (driver.QueueSnapshot, error) {
	var q, zero driver.QueueSnapshot
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') || !validQueueEncoding(raw) {
		return zero, driver.ErrDeliveryUnknown
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return zero, driver.ErrDeliveryUnknown
		}
		var dst *[]string
		switch key {
		case "steering":
			dst = &q.Steering
		case "followUp":
			dst = &q.FollowUp
		default:
			if d.Decode(new(json.RawMessage)) != nil {
				return zero, driver.ErrDeliveryUnknown
			}
			continue
		}
		var items []*string
		if *dst != nil || d.Decode(&items) != nil || items == nil {
			return zero, driver.ErrDeliveryUnknown
		}
		*dst = make([]string, len(items))
		for i, item := range items {
			if item == nil {
				return zero, driver.ErrDeliveryUnknown
			}
			(*dst)[i] = *item
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || q.Steering == nil || q.FollowUp == nil {
		return zero, driver.ErrDeliveryUnknown
	}
	return q, nil
}
