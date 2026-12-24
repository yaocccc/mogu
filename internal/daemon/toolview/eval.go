package toolview

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/view"
)

type driverTool struct {
	driver, tool string
}

// Registry selects one declaration per kind, driver and tool.
type Registry struct {
	cards          map[driverTool]*Template
	usage          map[driverTool]*Template
	secret         [32]byte
	usageRevisions map[string]string
}

func New(templates ...*Template) *Registry {
	r := &Registry{
		cards: make(map[driverTool]*Template),
		usage: make(map[driverTool]*Template),
	}
	rand.Read(r.secret[:])
	for _, t := range templates {
		if t == nil || t.kind == "summary" {
			continue
		}
		byKey := r.cards
		if t.kind == "usage" {
			byKey = r.usage
		}
		for _, target := range t.targets {
			if old := byKey[target]; old == nil || old.plugin > t.plugin {
				byKey[target] = t
			}
		}
	}
	r.usageRevisions = usageRevisions(r.usage)
	return r
}

func (r *Registry) lookupCard(driver, name string) *Template {
	if r == nil || len(r.cards) == 0 {
		return nil
	}
	return lookupTemplate(r.cards, driver, name)
}

func (r *Registry) lookupUsage(driver, name string) *Template {
	if r == nil || len(r.usage) == 0 {
		return nil
	}
	return lookupTemplate(r.usage, driver, name)
}

func lookupTemplate(byKey map[driverTool]*Template, driver, name string) *Template {
	if len(name) > 4096 {
		return nil
	}
	// A qualified server/tool is one exact address, never a dot namespace.
	if strings.IndexByte(name, '/') < 0 || !drivers[driver].QualifiedNames {
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			name = name[i+1:]
		}
	}
	return byKey[driverTool{driver: driver, tool: name}]
}

func normalizeToolName(qualified bool, name string) string {
	if len(name) > 4096 {
		return ""
	}
	// A qualified server/tool is one exact address, never a dot namespace.
	if !qualified || strings.IndexByte(name, '/') < 0 {
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			name = name[i+1:]
		}
	}
	return name
}

func (r *Registry) Has(driver, name string) bool { return r.lookupCard(driver, name) != nil }

// Bound work independently of the final wire size. For example a nested count
// can rescan the same root array per row without producing much output.
type evaluation struct {
	arguments, details *node
	steps, bytes       int
	remaining          int // raw text allowance before JSON escaping and framing
}

func (e *evaluation) spend(size int) bool {
	e.steps--
	e.bytes -= size
	return e.ok()
}
func (e *evaluation) ok() bool { return e.steps >= 0 && e.bytes >= 0 && e.remaining >= 0 }

func newEvaluation() *evaluation {
	return &evaluation{steps: 65536, bytes: 4 << 20}
}

func (t *Template) start(arguments, details json.RawMessage) *evaluation {
	e := newEvaluation()
	var err error
	if len(arguments) != 0 {
		e.arguments, err = parse(arguments, maxInput, 65536)
		if err != nil {
			return nil
		}
	}
	if len(details) != 0 {
		e.details, err = parse(details, maxInput, 65536)
		if err != nil {
			return nil
		}
	}
	if !e.matches(t.root.get("when"), nil) || !e.ok() {
		return nil
	}
	return e
}

func (e *evaluation) lookup(path, row *node) *node {
	if path == nil || !e.spend(0) {
		return nil
	}
	n := row
	switch path.path[0] {
	case "arguments":
		n = e.arguments
	case "details":
		n = e.details
	}
	for _, key := range path.path[1:] {
		n = n.get(key)
	}
	if n.missing() {
		return nil
	}
	return n
}

func (n *node) missing() bool {
	return n == nil || n.scalar == nil && n.obj == nil && n.list == nil
}

func (e *evaluation) matches(c, row *node) bool {
	if c == nil {
		return true
	}
	if !e.spend(0) {
		return false
	}
	for _, part := range c.get("all").items() {
		if !e.matches(part, row) {
			return false
		}
	}
	if anyOf := c.get("any"); anyOf != nil {
		for _, part := range anyOf.list {
			if !e.ok() {
				return false
			}
			if e.matches(part, row) {
				return true
			}
		}
		return false
	}
	if c.get("all") != nil {
		return true
	}
	n := e.lookup(c.get("path"), row)
	if c.get("nonBlank") != nil {
		s := n.str()
		return e.spend(len(s)) && c.flag("nonBlank") == (strings.TrimSpace(s) != "")
	}
	if c.get("exists") != nil {
		return c.flag("exists") == (n != nil)
	}
	if n == nil || n.scalar == nil {
		return c.get("ne") != nil
	}
	if in := c.get("in"); in != nil {
		for _, v := range in.list {
			if !e.spend(len(v.raw)) {
				return false
			}
			if v.scalar == n.scalar {
				return true
			}
		}
		return false
	}
	if v := c.get("eq"); v != nil {
		return e.spend(len(v.raw)) && v.scalar == n.scalar
	}
	v := c.get("ne")
	return e.spend(len(v.raw)) && v.scalar != n.scalar
}

// Remove terminal commands (including OSC payloads), then strip any remaining
// control characters. Use only linear-time regular expressions on native data.
var ansi = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]|(?:\x1b[]PX^_]|\x{9d})[^\x07\x1b\x{9c}]*(?:\x07|\x1b\\|\x{9c}|$)|\x1b[ -/]*[@-~]`)

func clean(s string) string {
	if strings.ContainsAny(s, "\x1b\u009b\u009d") {
		s = ansi.ReplaceAllString(s, "")
	}
	if strings.IndexFunc(s, unsafeRune) < 0 && utf8.ValidString(s) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unsafeRune(r) {
			return -1
		}
		return r
	}, s)
}

func (e *evaluation) format(n *node, format string) string {
	if n == nil || !e.spend(len(n.raw)) {
		return ""
	}
	switch format {
	case "lines":
		if n.list == nil {
			return lineValue(n)
		}
		var b strings.Builder
		for _, item := range n.list {
			if !e.spend(0) {
				return ""
			}
			if text := lineValue(item); text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString("• ")
				b.WriteString(text)
			}
		}
		return b.String()
	case "preview":
		// A title-sized excerpt, without formatting an entire report as JSON.
		if len(n.list) > 0 {
			n = n.list[0]
		}
		line, _, more := strings.Cut(strings.TrimSpace(clean(n.str())), "\n")
		count := 0
		for i := range line {
			if count == 96 {
				return line[:i] + "…"
			}
			count++
		}
		if more {
			return strings.TrimSpace(line) + "…"
		}
		return line
	case "json":
		var b bytes.Buffer
		if json.Compact(&b, n.raw) != nil {
			return ""
		}
		return b.String()
	case "tokens":
		x, ok := number(n)
		if !ok {
			return ""
		}
		if x >= 1e6 {
			return fmt.Sprintf("%.1fM", x/1e6)
		}
		if x >= 1000 {
			return fmt.Sprintf("%.1fk", x/1000)
		}
		return fmt.Sprintf("%.0f", x)
	case "tokens_k":
		// Decimal thousands, rounded half up to whole K; no M unit.
		x, ok := number(n)
		switch {
		case !ok:
			return ""
		case x > 0 && x < 500:
			return "<1K"
		}
		return fmt.Sprintf("%.0fK", math.Round(x/1000))
	case "duration":
		ms, ok := n.integer()
		if !ok || ms < 0 || ms > int64((1<<63-1)/time.Millisecond) {
			return ""
		}
		return (time.Duration(ms) * time.Millisecond).String()
	case "time":
		ms, ok := n.integer()
		if !ok {
			return ""
		}
		return time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	if _, ok := n.scalar.(string); ok {
		return n.str()
	}
	if n.scalar != nil {
		return string(n.raw)
	}
	return ""
}

// Keep structured values intact without recursively expanding nested arrays.
func lineValue(n *node) string {
	if s, ok := n.scalar.(string); ok {
		s = clean(s)
		if strings.TrimSpace(s) == "" {
			return ""
		}
		return s
	}
	if n.scalar == nil && n.obj == nil && len(n.list) == 0 {
		return ""
	}
	return string(n.raw)
}

func number(n *node) (float64, bool) {
	if n != nil && len(n.raw) <= 64 {
		if v, ok := n.scalar.(json.Number); ok {
			x, err := v.Float64()
			if err == nil && x >= 0 {
				return x, true
			}
		}
	}
	return 0, false
}

func style(span view.PluginSpan, n *node) view.PluginSpan {
	if t := n.get("tone"); t != nil {
		span.Tone = t.str()
	}
	span.Bold = span.Bold || n.flag("bold")
	span.Italic = span.Italic || n.flag("italic")
	span.Underline = span.Underline || n.flag("underline")
	span.Strike = span.Strike || n.flag("strike")
	span.Code = span.Code || n.flag("code")
	return span
}

type scope struct {
	row   *node
	timer **view.DisplayTimer
}

func (e *evaluation) spans(v *node, s scope) []view.PluginSpan {
	return e.appendValue(nil, v, s, view.PluginSpan{})
}

const maxGroups = 64

// countBy renders "N key" groups in first-seen order, skipping null items.
// Keys are trimmed short identifiers; others use the literal missing key or are
// skipped. Exceeding the group or work budget yields nothing, never a partial count.
func (e *evaluation) countBy(v, row *node) (string, bool) {
	missing := v.get("missing").str()
	var order []string
	counts := make(map[string]int)
	for _, item := range e.lookup(v.get("countBy"), row).items() {
		if !e.spend(0) {
			return "", false
		}
		if item.missing() {
			continue
		}
		key := ""
		if k := e.lookup(v.get("key"), item); k != nil {
			if _, ok := k.scalar.(string); ok && len(k.raw) <= 256 {
				key = strings.TrimSpace(k.str())
			}
		}
		if !identifier.MatchString(key) {
			key = missing
		}
		if key == "" || !e.spend(len(key)) {
			if !e.ok() {
				return "", false
			}
			continue
		}
		if counts[key] == 0 {
			if len(order) == maxGroups {
				return "", false
			}
			order = append(order, key)
		}
		counts[key]++
	}
	parts := make([]string, 0, 2*len(order))
	for _, key := range order {
		parts = append(parts, strconv.Itoa(counts[key]), key)
	}
	return strings.Join(parts, " "), true
}

func (e *evaluation) appendValue(out []view.PluginSpan, v *node, s scope, span view.PluginSpan) []view.PluginSpan {
	if v == nil || !e.spend(0) {
		return out
	}
	span = style(span, v)
	var text string
	switch {
	case v.list != nil:
		for _, part := range v.list {
			out = e.appendValue(out, part, s, span)
			if !e.ok() {
				break
			}
		}
		return out
	case v.get("first") != nil:
		for _, part := range v.get("first").list {
			var timer *view.DisplayTimer
			result := e.appendValue(out, part, scope{s.row, &timer}, span)
			if timer != nil && s.timer != nil && *s.timer == nil {
				*s.timer = timer
			}
			if len(result) > len(out) || timer != nil || !e.ok() {
				return result
			}
		}
		return out
	case v.get("elapsed") != nil:
		x := v.get("elapsed")
		from, _ := e.lookup(x.get("from"), s.row).integer()
		to, _ := e.lookup(x.get("to"), s.row).integer()
		if from > 0 && s.timer != nil && *s.timer == nil {
			*s.timer = &view.DisplayTimer{StartedAt: from, FinishedAt: max(to, 0)}
		}
		return out
	case v.get("count") != nil:
		items := e.lookup(v.get("count"), s.row).items()
		count := len(items)
		if where := v.get("where"); where != nil {
			count = 0
			for _, item := range items {
				if e.matches(where, item) {
					count++
				}
				if !e.ok() {
					return out
				}
			}
		}
		text = strconv.Itoa(count)
	case v.get("countBy") != nil:
		// Gate the whole count like its list, even when a higher-priority
		// list is present but empty and "first" tries the next candidate.
		if !e.matches(v.get("when"), s.row) {
			return out
		}
		var ok bool
		if text, ok = e.countBy(v, s.row); !ok {
			return out
		}
	case v.get("last") != nil:
		// Select only from the last matching item; never fall back to earlier ones.
		items := e.lookup(v.get("last"), s.row).items()
		where := v.get("where")
		for i := len(items) - 1; i >= 0; i-- {
			if !e.spend(0) {
				return out
			}
			if e.matches(where, items[i]) {
				text = e.format(e.lookup(v.get("select"), items[i]), v.get("format").str())
				break
			}
			if !e.ok() {
				return out
			}
		}
	case v.get("path") != nil:
		text = e.format(e.lookup(v.get("path"), s.row), v.get("format").str())
		if m := v.get("map"); m != nil {
			if mapped := m.get(text); mapped != nil {
				return e.appendValue(out, mapped, s, span)
			}
			if v.get("default") != nil {
				text = ""
			}
		}
		if text == "" {
			return e.appendValue(out, v.get("default"), s, span)
		}
	case v.get("text") != nil:
		text = v.get("text").str()
	default:
		text = v.str()
	}
	if text != "" && e.spend(len(text)) {
		span.Text = clean(text)
		if span.Text != "" {
			out = append(out, span)
		}
	}
	return out
}
