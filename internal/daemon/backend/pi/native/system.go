package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver/contextdata"
)

// Keep only lengths and the current public declarations during replay.
type system struct {
	seen     bool
	body     int
	sections map[string]int
	tools    map[string]contextdata.ContextTool
}

// Count the complete declaration, but decode only the two public fields.
// In particular, do not keep a copy of the parameter schema.
type declaration contextdata.ContextTool

func (t *declaration) UnmarshalJSON(raw []byte) error {
	var v struct{ Name, Description string }
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if v.Name == "" {
		return errors.New("missing tool name")
	}
	*t = declaration{Name: v.Name, Description: description(v.Description), Tokens: tokens(UTF16Len(string(raw)))}
	return nil
}

// Same budget as content arrays and the active tool set.
const maxEntries = 8192

var errLimit = errors.New("system patch too large")

// each streams one JSON object or array (null is empty). Even an 8 MiB
// patch can hold millions of tiny members, so fail before collecting more.
func each(d *json.Decoder, open json.Delim, f func() error) error {
	tok, err := d.Token()
	if err != nil || tok == nil {
		return err
	}
	if tok != open {
		return errLimit
	}
	for i := 0; d.More(); i++ {
		if i >= maxEntries {
			return errLimit
		}
		if err := f(); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

// fields streams object members, passing the key to f.
func fields(d *json.Decoder, f func(string) error) error {
	return each(d, '{', func() error {
		key, err := d.Token()
		if err != nil {
			return err
		}
		return f(key.(string))
	})
}

type section struct {
	key  string
	n    int
	drop bool
}

type delta struct {
	role     string
	content  json.RawMessage
	sections []section
	removed  []string
	added    []declaration
}

// decode keeps only names, lengths and public declarations, never values.
func (p *delta) decode(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	err := fields(d, func(key string) error {
		switch strings.ToLower(key) {
		case "role":
			return d.Decode(&p.role)
		case "content":
			return d.Decode(&p.content)
		case "sections":
			p.sections = p.sections[:0]
			return fields(d, func(name string) error {
				var v *string
				if err := d.Decode(&v); err != nil {
					return err
				}
				sec := section{key: name, drop: v == nil}
				if v != nil {
					sec.n = UTF16Len(*v)
				}
				p.sections = append(p.sections, sec)
				return nil
			})
		case "toolsremoved":
			p.removed = p.removed[:0]
			return each(d, '[', func() error {
				var t struct{ Name string }
				if err := d.Decode(&t); err != nil {
					return err
				}
				if t.Name == "" {
					return errors.New("missing tool name")
				}
				p.removed = append(p.removed, t.Name)
				return nil
			})
		case "toolsadded":
			p.added = p.added[:0]
			return each(d, '[', func() error {
				var t declaration
				if err := d.Decode(&t); err != nil {
					return err
				}
				p.added = append(p.added, t)
				return nil
			})
		}
		var skip json.RawMessage
		return d.Decode(&skip)
	})
	if err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errLimit // trailing data
	}
	return nil
}

// A malformed or oversized delta invalidates the entire overlay: a missed
// removal must never leave an old description on display.
func (s *system) apply(raw json.RawMessage) bool {
	var delta delta
	if delta.decode(raw) != nil || delta.role != "system" {
		return false
	}
	if s.sections == nil {
		s.sections = make(map[string]int)
		s.tools = make(map[string]contextdata.ContextTool)
	}
	if len(delta.content) > 0 && string(delta.content) != "null" {
		c := content(delta.content)
		if c.partial {
			return false
		}
		if s.body > 0 && c.body > 0 {
			s.body += 2 // Pi joins successive prompt strings with a blank line.
		}
		s.body += c.body
	}
	for _, sec := range delta.sections {
		if sec.drop {
			delete(s.sections, sec.key)
			continue
		}
		s.sections[sec.key] = sec.n
		if len(s.sections) > maxEntries {
			return false
		}
	}
	for _, name := range delta.removed {
		delete(s.tools, name)
	}
	for _, t := range delta.added {
		s.tools[t.Name] = contextdata.ContextTool(t)
		if len(s.tools) > maxEntries {
			return false
		}
	}
	s.seen = s.seen || s.body > 0 || len(delta.sections)+len(delta.added)+len(delta.removed) > 0
	return true
}

func (s *system) finish(out *breakdown) {
	n := s.body
	for k, v := range s.sections {
		switch k {
		case "project_context":
			out.add("instructions", v)
		case "skills":
			out.add("skills", v)
		default:
			n += v
		}
	}
	out.add("system", n)
	// Bound only the final public list, not the stream of patches.
	for _, name := range slices.Sorted(maps.Keys(s.tools)) {
		t := s.tools[name]
		out.Categories["tools"] += t.Tokens
		if len(out.Tools) >= 64 || len(name) > 128 || !identifier.MatchString(name) || contextdata.PrivateText(name) {
			out.Partial = true
			continue
		}
		out.Tools = append(out.Tools, t)
	}
}

var identifier = regexp.MustCompile(`^[\pL\pN_$][\pL\pN\pM_.$-]*$`)
var pathChar = regexp.MustCompile(`[/\\]`)

// Slash forms that cannot name a file: Pi's quoted '/' suffix, extension-only
// globs and a closed set of word alternatives. Anything else, such as
// private/path, ./foo or src/**/*.go, still hides the description.
var publicSlash = regexp.MustCompile(`^(?:/|(?:\*\*/)+\*\.[a-z0-9]{1,8}|and/or|read/write|offset/limit|input/output|stdout/stderr)$`)

func description(s string) string {
	if len(s) > 16384 {
		return ""
	}
	// Fold only ordinary line breaks and tabs; other controls stay unsafe.
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	if contextdata.PrivateText(s) {
		return ""
	}
	// Check again after folding Unicode spaces such as U+00A0, which can
	// otherwise split a token from its assignment.
	s = strings.Join(strings.Fields(s), " ")
	words := strings.Split(s, " ")
	for i, w := range words {
		if strings.Contains(w, "/") && publicSlash.MatchString(strings.TrimRight(strings.TrimLeft(w, `'"(`), `'"),.;:`)) {
			words[i] = "x"
		}
	}
	// Check the full declaration before clipping; never expose half a secret.
	if pathChar.MatchString(strings.Join(words, " ")) || contextdata.PrivateText(s) {
		return ""
	}
	if len(s) > 512 {
		n := 512 - len("…")
		for !utf8.RuneStart(s[n]) {
			n--
		}
		return s[:n] + "…"
	}
	return strings.Clone(s)
}
