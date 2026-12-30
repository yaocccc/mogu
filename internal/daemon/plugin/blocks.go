package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// Transient read-only Lua input, normalized before encoding as view.DisplayBlock.
type block struct {
	Kind      string     `json:"kind"`
	Key       string     `json:"key,omitempty"`
	Label     string     `json:"label,omitempty"`
	Tone      string     `json:"tone,omitempty"`
	Text      string     `json:"text,omitempty"`
	Spans     []Span     `json:"spans,omitempty"`
	Percent   *float64   `json:"percent,omitempty"`
	ResetAt   int64      `json:"resetAt,omitempty"`
	Collapsed bool       `json:"collapsed,omitempty"`
	Omitted   int        `json:"omitted,omitempty"`
	Rows      []row      `json:"rows,omitempty"`
	Blocks    []block    `json:"blocks,omitempty"`
	Table     [][]string `json:"table,omitempty"`
	Tabs      []tab      `json:"tabs,omitempty"`
}

type row struct {
	Key         string  `json:"key,omitempty"`
	Spans       []Span  `json:"spans,omitempty"`
	Meta        []Span  `json:"meta,omitempty"`
	Hint        []Span  `json:"hint,omitempty"`
	Marker      []Span  `json:"marker,omitempty"`
	MarkerLabel string  `json:"markerLabel,omitempty"`
	Timer       *timer  `json:"timer,omitempty"`
	Checked     *bool   `json:"checked,omitempty"`
	Collapsed   bool    `json:"collapsed,omitempty"`
	Blocks      []block `json:"blocks,omitempty"`
}

type timer struct {
	StartedAt  int64 `json:"startedAt"`
	FinishedAt int64 `json:"finishedAt,omitempty"`
}

type tab struct {
	Key    string  `json:"key"`
	Title  string  `json:"title"`
	Blocks []block `json:"blocks"`
}

const maxOpenBytes = 256 << 10

func parseOpen(value lua.LValue) (string, error) {
	if !blockTree(value, maxOpenBytes) {
		return "", errBlocks
	}
	p := blockParser{container: true}
	t := p.object(value, "kind", "title", "blocks")
	kind := p.str(t, "kind", 16, true)
	title := p.str(t, "title", 256, true)
	if p.bad || kind != "modal" && kind != "inspector" {
		return "", errBlocks
	}
	blocks := p.blocks(t.RawGetString("blocks"), 0)
	if p.bad || len(blocks) == 0 {
		return "", errBlocks
	}
	body, err := json.Marshal(struct {
		Container string  `json:"container"`
		Title     string  `json:"title"`
		Blocks    []block `json:"blocks"`
	}{kind, title, blocks})
	if err != nil || len(body) > maxOpenBytes {
		return "", errBlocks
	}
	return string(body), nil
}

// A parser handles just one contribution. Validation is sticky: never publish
// a prefix or report the offending plugin value in diagnostics.
type blockParser struct {
	container bool
	bad       bool
	lines     []string
}

func (p *blockParser) cardLine(text string) {
	if !p.container {
		p.lines = append(p.lines, text)
	}
}

var errBlocks = errors.New("invalid display blocks")

func parseSummary(card Card, value lua.LValue) (Card, error) {
	if !blockTree(value, 16<<10) {
		return Card{}, errBlocks
	}
	var p blockParser
	blocks := p.blocks(value, 0)
	if p.bad {
		return Card{}, errBlocks
	}
	if len(blocks) == 0 {
		return Card{}, nil
	}
	card.Text = strings.Join(p.lines, "\n")
	if strings.TrimSpace(card.Text) == "" {
		return Card{}, errBlocks
	}
	// Include escaped title, ID and fallback in the card total. The
	// unfilled Blocks string contributes two conservative extra bytes.
	envelope, _ := json.Marshal(card)
	body, err := json.Marshal(blocks)
	if err != nil || len(body)+len(envelope) > 24<<10 {
		return Card{}, errBlocks
	}
	card.Blocks = string(body)
	return card, nil
}

// Bound the original graph before inline parsing, including keys and
// ignored fields. Reject aliasing as well as cycles so even a
// tiny DAG cannot expand into an enormous tree. Check encoded size separately.
func blockTree(value lua.LValue, remaining int) bool {
	seen := map[*lua.LTable]bool{}
	var visit func(lua.LValue, int) bool
	visit = func(v lua.LValue, depth int) bool {
		remaining--
		if depth > 24 || remaining < 0 {
			return false
		}
		switch x := v.(type) {
		case *lua.LTable:
			if seen[x] || len(seen) >= 2048 {
				return false
			}
			seen[x] = true
			for k, val := x.Next(lua.LNil); k != lua.LNil; k, val = x.Next(k) {
				if !visit(k, depth+1) || !visit(val, depth+1) {
					return false
				}
			}
		case lua.LString:
			remaining -= len(x)
		case lua.LNumber, lua.LBool:
		default:
			return false
		}
		return remaining >= 0
	}
	return visit(value, 0)
}

func (p *blockParser) require(ok bool) {
	if !ok {
		p.bad = true
	}
}

func (p *blockParser) object(v lua.LValue, fields ...string) *lua.LTable {
	t, ok := v.(*lua.LTable)
	if !ok {
		p.bad = true
		return &lua.LTable{}
	}
	for k, _ := t.Next(lua.LNil); k != lua.LNil; k, _ = t.Next(k) {
		key, ok := k.(lua.LString)
		p.require(ok && slices.Contains(fields, string(key)))
	}
	return t
}

func (p *blockParser) array(v lua.LValue, max int) []lua.LValue {
	t, ok := v.(*lua.LTable)
	if !ok {
		p.bad = true
		return nil
	}
	var items []lua.LValue
	for k, item := t.Next(lua.LNil); k != lua.LNil; k, item = t.Next(k) {
		if k != lua.LNumber(len(items)+1) || len(items) >= max {
			p.bad = true
			return nil
		}
		items = append(items, item)
	}
	return items
}

func (p *blockParser) str(t *lua.LTable, key string, limit int, required bool) string {
	v := t.RawGetString(key)
	if !required && v == lua.LNil {
		return ""
	}
	s, ok := inlineText(v, limit, false)
	p.require(ok && strings.TrimSpace(s) != "")
	return s
}

func (p *blockParser) integer(t *lua.LTable, key string, max int64) int64 {
	v := t.RawGetString(key)
	if v == lua.LNil {
		return 0
	}
	n, ok := v.(lua.LNumber)
	p.require(ok && n >= 0 && n <= lua.LNumber(max) && lua.LNumber(int64(n)) == n)
	return int64(n)
}

func (p *blockParser) flag(t *lua.LTable, key string) *bool {
	v := t.RawGetString(key)
	if v == lua.LNil {
		return nil
	}
	b, ok := v.(lua.LBool)
	p.require(ok)
	return new(bool(b))
}

// Non-empty keys must be unique among siblings.
func (p *blockParser) checkKey(key string, seen map[string]bool) {
	if key != "" {
		p.require(!seen[key])
		seen[key] = true
	}
}

func (p *blockParser) blocks(raw lua.LValue, depth int) []block {
	if depth > 6 {
		p.bad = true
		return nil
	}
	seen := map[string]bool{}
	out := []block{}
	for _, v := range p.array(raw, 128) {
		t, ok := v.(*lua.LTable)
		if !ok || p.bad {
			p.bad = true
			return nil
		}
		b := block{Kind: p.str(t, "kind", 16, true), Key: p.str(t, "key", 128, false), Label: p.str(t, "label", 256, false)}
		b.Tone, ok = inlineTone(t, "")
		p.require(ok)
		b.Omitted = int(p.integer(t, "omitted", math.MaxInt32))
		p.checkKey(b.Key, seen)
		fields := []string{"kind", "key", "tone", "label", "omitted"}
		switch b.Kind {
		case "section":
			fields = append(fields, "blocks", "collapsed")
			p.require(b.Label != "")
			if c := p.flag(t, "collapsed"); c != nil {
				b.Collapsed = *c
			}
			p.cardLine(b.Label)
			b.Blocks = p.blocks(t.RawGetString("blocks"), depth+1)
		case "list":
			fields = append(fields, "rows")
			if b.Label != "" {
				p.cardLine(b.Label)
			}
			b.Rows = p.rows(t.RawGetString("rows"), depth)
		case "table":
			fields = append(fields, "table")
			if b.Label != "" {
				p.cardLine(b.Label)
			}
			b.Table = p.matrix(t.RawGetString("table"))
		case "tabs":
			fields = append(fields, "tabs")
			p.require(p.container)
			b.Tabs = p.tabs(t.RawGetString("tabs"), depth)
		case "meter":
			fields = append(fields, "percent", "resetAt")
			n, ok := t.RawGetString("percent").(lua.LNumber)
			p.require(ok && n >= 0 && n <= 100 && b.Label != "")
			b.Percent = new(float64(n))
			b.ResetAt = p.integer(t, "resetAt", maxDisplayTime)
			p.cardLine(fmt.Sprintf("%s: %.4g%%", b.Label, n))
		case "line", "heading", "field", "text", "markdown", "code", "output":
			fields = append(fields, "text", "markdown", "spans")
			p.leaf(t, &b)
		default:
			p.bad = true
		}
		p.object(t, fields...)
		out = append(out, b)
	}
	return out
}

const maxDisplayTime = 253402300799999 // last Unix millisecond of year 9999

func (p *blockParser) leaf(t *lua.LTable, b *block) {
	limit := 2048
	if p.container {
		limit = 64 << 10
	}
	text, spans, ok := readInline(t, limit, true)
	p.require(ok && strings.TrimSpace(text) != "")
	if b.Kind == "markdown" && t.RawGetString("text") != lua.LNil {
		text, spans, ok = inlineMarkdown(text, b.Tone)
		p.require(ok && strings.TrimSpace(text) != "")
	}
	// Rich Markdown is resolved here, not re-parsed with a client dialect.
	if b.Kind == "markdown" {
		b.Kind = "text"
	}
	if b.Kind == "code" || b.Kind == "output" {
		p.require(t.RawGetString("text") != lua.LNil)
		b.Text = text
	} else if len(spans) != 0 {
		b.Spans = spans
	} else {
		b.Text = text
	}
	if b.Kind == "field" {
		p.require(b.Label != "")
		text = b.Label + ": " + text
	}
	p.cardLine(text)
}

func (p *blockParser) matrix(raw lua.LValue) [][]string {
	var out [][]string
	for _, r := range p.array(raw, 128) {
		var cells []string
		for _, v := range p.array(r, 32) {
			s, ok := inlineText(v, 2048, true)
			p.require(ok)
			cells = append(cells, s)
		}
		p.require(len(cells) > 0 && (len(out) == 0 || len(cells) == len(out[0])))
		p.cardLine(strings.Join(cells, " | "))
		out = append(out, cells)
	}
	p.require(len(out) > 0)
	return out
}

func (p *blockParser) tabs(raw lua.LValue, depth int) []tab {
	seen := map[string]bool{}
	var tabs []tab
	for _, v := range p.array(raw, 16) {
		t := p.object(v, "key", "title", "blocks")
		item := tab{Key: p.str(t, "key", 128, true), Title: p.str(t, "title", 128, true)}
		p.checkKey(item.Key, seen)
		item.Blocks = p.blocks(t.RawGetString("blocks"), depth+1)
		tabs = append(tabs, item)
	}
	p.require(len(tabs) > 0)
	return tabs
}
