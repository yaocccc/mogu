package toolview

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const maxRows = 64

var (
	identifier = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	method     = regexp.MustCompile(`^[a-z][a-z0-9_]*\.transcript$`)
)

// Template is a validated, immutable declaration. No plugin code runs during evaluation.
type Template struct {
	plugin      string
	keys        []string
	root        *node
	hasChildren bool
}

func (t *Template) Keys() []string { return slices.Clone(t.keys) }

// SubsessionRPC is the read-only child-session method, or empty.
func (t *Template) SubsessionRPC() string { return t.root.get("subsession").get("rpc").str() }

// Compile validates one declaration, including branches that might never render.
func Compile(plugin string, raw []byte) (*Template, error) {
	if !identifier.MatchString(plugin) {
		return nil, errors.New("invalid tool view plugin id")
	}
	n, err := parse(raw, 64<<10, 2048)
	if err != nil {
		return nil, err
	}
	c := compiler{}
	messages := n.get("subsession").get("messages")
	c.checkTree(n, messages)
	if !c.fields(n, "driver tool", "when expanded genericDetail card detail subsession usage") {
		return nil, c.err
	}
	name := n.get("tool").str()
	server, tool, qualified := strings.Cut(name, "/")
	if !identifier.MatchString(server) || qualified && !identifier.MatchString(tool) {
		return nil, errors.New("invalid tool view tool name")
	}
	t := &Template{plugin: plugin, root: n}
	for _, d := range n.get("driver").items() {
		driver := d.str()
		if qualified && driver != "codex" {
			return nil, errors.New("qualified tool names require codex")
		}
		key := driver + ":" + name
		if (driver != "pi" && driver != "codex") || slices.Contains(t.keys, key) {
			return nil, errors.New("invalid or duplicate tool view driver")
		}
		t.keys = append(t.keys, key)
	}
	if len(t.keys) == 0 {
		return nil, errors.New("tool view needs a driver array")
	}
	if sub := n.get("subsession"); sub != nil && c.fields(sub, "rpc", "header intro collapseTools messages") {
		rpc := sub.get("rpc").str()
		if !slices.Contains(t.keys, "pi:"+name) || len(rpc) > 128 || !method.MatchString(rpc) {
			return nil, errors.New("invalid tool view subsession RPC or driver")
		}
		if messages != nil {
			if err := compileMessages(messages); err != nil {
				return nil, err
			}
		}
		c.blocks(sub.get("header"), 1)
		c.blocks(sub.get("intro"), 1)
		c.allowOpen = true
	}
	c.condition(n.get("when"), 0)
	card := n.get("card")
	if card == nil && n.get("detail") == nil {
		return nil, errors.New("tool view needs card or detail")
	}
	if card != nil && c.fields(card, "", "title badge blocks") {
		c.value(card.get("title"), 0)
		c.value(card.get("badge"), 0)
		c.blocks(card.get("blocks"), 0)
	}
	c.blocks(n.get("detail"), 0)
	usage := n.get("usage")
	c.usage(usage)
	t.hasChildren = c.opens > 0
	if usage != nil || t.hasChildren {
		c.detailsOnly(n.get("when"))
		c.detailsOnly(usage)
	}
	if c.err != nil {
		return nil, c.err
	}
	return t, nil
}

// Replay layouts have a separate 256-node budget (including literal map
// spans). Their only data source is the matched message object.
func compileMessages(messages *node) error {
	c := compiler{message: true}
	c.checkTree(messages, nil)
	if !c.fields(messages, "", "user assistant") {
		return c.err
	}
	for _, m := range messages.obj {
		if !c.fields(m, "source when blocks", "") {
			return c.err
		}
		if !oneOf(m.get("source").str(), "json json_line") {
			c.fail("invalid message source")
		}
		c.condition(m.get("when"), 0)
		c.blocks(m.get("blocks"), 0)
	}
	return c.err
}

type compiler struct {
	message   bool
	err       error
	nodes     int
	allowOpen bool
	opens     int
}

func (c *compiler) fail(msg string) {
	if c.err == nil {
		c.err = errors.New("tool view: " + msg)
	}
}

func unsafeRune(r rune) bool {
	return unicode.IsControl(r) && r != '\n' && r != '\t' || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069'
}

// Count declaration objects and array entries (including literal spans), not
// individual attributes such as a span's bold or tone flags.
func (c *compiler) checkTree(n, skip *node) {
	if n == skip {
		return
	}
	if n.obj != nil {
		c.nodes++
	}
	if n.scalar == nil && len(n.obj) == 0 && len(n.list) == 0 {
		c.fail("null or empty container")
	}
	if strings.IndexFunc(n.str(), unsafeRune) >= 0 {
		c.fail("invalid text")
	}
	for k, v := range n.obj {
		if strings.IndexFunc(k, unsafeRune) >= 0 {
			c.fail("invalid key")
		}
		c.checkTree(v, skip)
	}
	for _, v := range n.list {
		if v.obj == nil {
			c.nodes++
		}
		c.checkTree(v, skip)
	}
	if c.nodes > 256 {
		c.fail("more than 256 nodes")
	}
}

func oneOf(s, choices string) bool {
	return slices.Contains(strings.Fields(choices), s)
}

func (c *compiler) fields(n *node, required, optional string) bool {
	if c.err != nil {
		return false
	}
	if n == nil || n.obj == nil {
		c.fail("expected object")
		return false
	}
	for _, k := range strings.Fields(required) {
		if n.get(k) == nil {
			c.fail("missing " + k)
			return false
		}
	}
	for k, v := range n.obj {
		if !oneOf(k, required+" "+optional) {
			c.fail(fmt.Sprintf("unknown field %.64q", k))
			return false
		}
		switch k {
		case "bold", "italic", "strike", "underline", "code", "expanded", "genericDetail", "collapsed", "collapseTools", "exists":
			if _, ok := v.scalar.(bool); !ok {
				c.fail(k + " must be boolean")
			}
		case "tone":
			if !oneOf(v.str(), "default muted dim accent success warning danger") {
				c.fail("invalid tone")
			}
		case "max_lines", "max_rows":
			x, ok := v.integer()
			if !ok || x < 1 || x > 65536 || k == "max_rows" && x > maxRows {
				c.fail("invalid " + k)
			}
		}
	}
	return c.err == nil
}

func (c *compiler) path(n *node, depth int) {
	if n == nil {
		return
	}
	p := splitPath(n.str())
	relative := p[0] == "" && n.str() != "" && (depth > 0 || c.message)
	absolute := !c.message && (p[0] == "arguments" || p[0] == "details")
	if len(p) > 8 || !(relative || absolute) {
		c.fail("invalid path root or depth")
		return
	}
	for _, part := range p[1:] {
		if !identifier.MatchString(part) {
			c.fail("invalid path component")
			return
		}
	}
	n.path = p
}

// Only inspect compiled paths: comparison literals may also look like paths.
func (c *compiler) detailsOnly(n *node) {
	if n == nil || c.err != nil {
		return
	}
	if len(n.path) > 0 && n.path[0] == "arguments" {
		c.fail("usage and subsession extraction cannot depend on arguments")
	}
	for _, child := range n.obj {
		c.detailsOnly(child)
	}
	for _, child := range n.list {
		c.detailsOnly(child)
	}
}

func (c *compiler) condition(n *node, depth int) {
	if n == nil {
		return
	}
	for _, op := range []string{"any", "all"} {
		if v := n.get(op); v != nil {
			if !c.fields(n, op, "") || v.list == nil {
				c.fail("expected condition array")
				return
			}
			for _, child := range v.list {
				c.condition(child, depth)
			}
			return
		}
	}
	if !c.fields(n, "path", "eq ne in exists") || len(n.obj) != 2 {
		c.fail("expected one comparison")
		return
	}
	c.path(n.get("path"), depth)
	if in := n.get("in"); in != nil {
		if in.list == nil {
			c.fail("expected in array")
		}
		for _, v := range in.list {
			if v.scalar == nil {
				c.fail("expected scalar")
			}
		}
	}
	for _, op := range []string{"eq", "ne"} {
		if v := n.get(op); v != nil && v.scalar == nil {
			c.fail("expected scalar")
		}
	}
}

const styles = "tone bold italic underline strike code"

func (c *compiler) value(v *node, depth int) {
	if v == nil || c.err != nil {
		return
	}
	if _, ok := v.scalar.(string); ok {
		return
	}
	if v.list != nil {
		for _, x := range v.list {
			c.value(x, depth)
		}
		return
	}
	switch {
	case v.get("text") != nil:
		if c.fields(v, "text", styles) {
			if _, ok := v.get("text").scalar.(string); !ok {
				c.fail("expected literal span text")
			}
		}
	case v.get("path") != nil:
		if !c.fields(v, "path", styles+" format map default") {
			return
		}
		c.path(v.get("path"), depth)
		c.format(v.get("format"))
		if m := v.get("map"); m != nil {
			if m.obj == nil || v.get("format") != nil {
				c.fail("expected enumeration without format")
			}
			for _, x := range m.obj {
				if _, ok := x.scalar.(string); ok {
					c.nodes++ // literal map entries also count as spans
					if c.nodes > 256 {
						c.fail("more than 256 nodes")
					}
				} else if x.get("text") == nil {
					c.fail("expected literal map span")
				}
				c.value(x, depth)
			}
		}
		c.value(v.get("default"), depth)
	case v.get("count") != nil:
		if c.fields(v, "count", styles+" where") {
			c.path(v.get("count"), depth)
			c.condition(v.get("where"), depth+1)
		}
	case v.get("countBy") != nil:
		// Group list items by a relative short key; see evaluation.countBy.
		if !c.fields(v, "countBy key", styles+" missing") {
			return
		}
		c.path(v.get("countBy"), depth)
		c.path(v.get("key"), depth+1)
		if p := v.get("key").path; c.err == nil && p[0] != "" {
			c.fail("key must be a relative path")
		}
		if m := v.get("missing"); m != nil && !identifier.MatchString(m.str()) {
			c.fail("missing must be a short identifier")
		}
	case v.get("last") != nil:
		// The last matching item of a list; where and select are relative to it.
		if !c.fields(v, "last select", styles+" where format") {
			return
		}
		c.path(v.get("last"), depth)
		c.condition(v.get("where"), depth+1)
		c.path(v.get("select"), depth+1)
		if p := v.get("select").path; c.err == nil && p[0] != "" {
			c.fail("select must be a relative path")
		}
		c.format(v.get("format"))
	case v.get("first") != nil:
		if !c.fields(v, "first", styles) || v.get("first").list == nil {
			c.fail("expected first array")
			return
		}
		c.value(v.get("first"), depth)
	case v.get("elapsed") != nil:
		e := v.get("elapsed")
		if c.fields(v, "elapsed", "") && c.fields(e, "from", "to") {
			c.path(e.get("from"), depth)
			c.path(e.get("to"), depth)
		}
	default:
		c.fail("unknown value expression")
	}
}

func (c *compiler) format(f *node) {
	if f != nil && !oneOf(f.str(), "text preview tokens tokens_k duration time json lines") {
		c.fail("invalid format")
	}
}

func (c *compiler) blocks(blocks *node, depth int) {
	if blocks == nil {
		return
	}
	if blocks.list == nil {
		c.fail("expected block array")
		return
	}
	for _, b := range blocks.list {
		if c.err != nil {
			return
		}
		before := c.opens
		c.condition(b.get("when"), depth)
		switch b.get("kind").str() {
		case "line":
			if c.fields(b, "kind spans", "when") {
				c.value(b.get("spans"), depth)
			}
		case "field":
			if c.fields(b, "kind label value", "when") {
				c.value(b.get("label"), depth)
				c.value(b.get("value"), depth)
			}
		case "heading":
			if c.fields(b, "kind text", "when") {
				c.value(b.get("text"), depth)
			}
		case "text", "markdown", "code":
			if c.fields(b, "kind value", "when max_lines") {
				c.value(b.get("value"), depth)
			}
		case "output":
			c.fields(b, "kind", "when max_lines")
		case "section":
			if c.fields(b, "kind title blocks", "when collapsed") {
				c.value(b.get("title"), depth)
				c.blocks(b.get("blocks"), depth)
			}
		case "list":
			if depth >= 2 {
				c.fail("more than two list levels")
				return
			}
			if !c.fields(b, "kind each row", "when max_rows") {
				return
			}
			c.path(b.get("each"), depth)
			row := b.get("row")
			if !c.fields(row, "", "spans meta marker markerLabel hint blocks when open collapsed") {
				return
			}
			if row.flag("collapsed") && (row.get("spans") == nil || row.get("open") != nil) {
				c.fail("collapsed row requires spans and cannot open a subsession")
				return
			}
			c.condition(row.get("when"), depth+1)
			for _, k := range []string{"spans", "meta", "marker", "markerLabel", "hint"} {
				c.value(row.get(k), depth+1)
			}
			c.blocks(row.get("blocks"), depth+1)
			if open := row.get("open"); open != nil && c.fields(open, "subsession", "") {
				if !c.allowOpen {
					c.fail("open requires subsession and cannot appear in header, intro or messages")
					return
				}
				sub := open.get("subsession")
				if !c.fields(sub, "ref", "index model active") {
					return
				}
				for _, k := range []string{"ref", "index", "model"} {
					c.path(sub.get(k), depth+1)
				}
				c.condition(sub.get("active"), depth+1)
				c.detailsOnly(sub)
				c.opens++
			}
		default:
			c.fail("invalid block kind")
		}
		// An open anywhere below this block depends on its guards and row source,
		// but not its presentation or any display-only siblings.
		if c.opens != before {
			c.detailsOnly(b.get("when"))
			c.detailsOnly(b.get("each"))
			c.detailsOnly(b.get("row").get("when"))
		}
	}
}
