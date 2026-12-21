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

// ValidRecordingMethod restricts a host-resolved reader to the same
// namespace as the declaration. A descriptor cannot choose an operation.
func ValidRecordingMethod(name string) bool {
	return len(name) <= 128 && method.MatchString(name)
}

// Template is a validated, immutable declaration. No plugin code runs during evaluation.
type Template struct {
	plugin string
	keys   []string
	root   *node
	kind   string
}

func (t *Template) Keys() []string { return slices.Clone(t.keys) }

// Kind disambiguates identical Keys across independent declarations.
func (t *Template) Kind() string { return t.kind }

// SubsessionRPC is the read-only child-session method, or empty.
func (t *Template) SubsessionRPC() string { return t.root.get("rpc").str() }

// Compile validates one declaration, including branches that might never render.
func Compile(plugin string, raw []byte) (*Template, error) {
	return compile(plugin, raw, "card")
}

// CompileUsage validates an independent live and/or final usage projection.
func CompileUsage(plugin string, raw []byte) (*Template, error) {
	return compile(plugin, raw, "usage")
}

// CompileSummary validates a standalone, read-only session summary source.
func CompileSummary(plugin string, raw []byte) (*Template, error) {
	return compile(plugin, raw, "summary")
}

// CompileTranscript validates a child reader and its optional replay layouts.
func CompileTranscript(plugin string, raw []byte) (*Template, error) {
	return compile(plugin, raw, "transcript")
}

func compile(plugin string, raw []byte, kind string) (*Template, error) {
	if !identifier.MatchString(plugin) {
		return nil, errors.New("invalid tool view plugin id")
	}
	n, err := parse(raw, 64<<10, 2048)
	if err != nil {
		return nil, err
	}
	c := compiler{summary: kind == "summary"}
	var messages *node
	required, optional := "card", "expanded views"
	switch kind {
	case "summary":
		optional = ""
	case "usage":
		required, optional = "each index", "batch live final"
	case "transcript":
		required, optional = "each index ref rpc", "active model header intro collapseTools messages"
		messages = n.get("messages")
	}
	c.checkTree(n, messages)
	if !c.fields(n, "driver tool "+required, "when "+optional) {
		return nil, c.err
	}
	name := n.get("tool").str()
	server, tool, qualified := strings.Cut(name, "/")
	if !identifier.MatchString(server) || qualified && !identifier.MatchString(tool) {
		return nil, errors.New("invalid tool view tool name")
	}
	t := &Template{plugin: plugin, root: n, kind: kind}
	for _, d := range n.get("driver").items() {
		driver := d.str()
		rules, ok := drivers[driver]
		key := driver + ":" + name
		if !ok || slices.Contains(t.keys, key) {
			return nil, errors.New("invalid or duplicate tool view driver")
		}
		if qualified && !rules.QualifiedNames {
			return nil, errors.New("driver does not support qualified tool names")
		}
		if kind == "transcript" && !rules.Transcripts {
			return nil, errors.New("driver does not support tool transcripts")
		}
		t.keys = append(t.keys, key)
	}
	if len(t.keys) == 0 {
		return nil, errors.New("tool view needs a driver array")
	}
	c.condition(n.get("when"), 0)
	switch kind {
	case "card":
		c.card(n)
	case "summary":
		if card := n.get("card"); c.fields(card, "blocks", "") {
			c.blocks(card.get("blocks"), 0)
		}
	case "usage":
		c.usage(n)
		c.detailsOnly(n)
	case "transcript":
		rpc := t.SubsessionRPC()
		if len(t.keys) != 1 || !ValidRecordingMethod(rpc) {
			return nil, errors.New("invalid tool view transcript RPC or driver")
		}
		c.path(n.get("each"), 0)
		c.relative(n.get("index"))
		c.relative(n.get("ref"))
		c.path(n.get("model"), 1)
		c.condition(n.get("active"), 1)
		c.detailsOnly(n)
		if messages != nil {
			if err := compileMessages(messages); err != nil {
				return nil, err
			}
		}
		c.blocks(n.get("header"), 1)
		c.blocks(n.get("intro"), 1)
	}
	if c.err != nil {
		return nil, c.err
	}
	return t, nil
}

func (c *compiler) relative(n *node) {
	c.path(n, 1)
	if c.err == nil && n.path[0] != "" {
		c.fail("expected relative path")
	}
}

func (c *compiler) card(n *node) {
	views := n.get("views")
	if views != nil {
		if views.obj == nil {
			c.fail("expected named views")
			return
		}
		for name, v := range views.obj {
			if !identifier.MatchString(name) || !c.fields(v, "title blocks", "each key") {
				c.fail("invalid named view")
				return
			}
			depth := 0
			if v.get("each") != nil || v.get("key") != nil {
				if v.get("each") == nil || v.get("key") == nil {
					c.fail("each and key must be paired")
					return
				}
				c.path(v.get("each"), 0)
				c.relative(v.get("key"))
				depth = 1
			}
			c.value(v.get("title"), depth)
			c.blocks(v.get("blocks"), depth)
		}
		c.views = views
	}
	card := n.get("card")
	if c.fields(card, "", "title badge blocks") {
		c.value(card.get("title"), 0)
		c.value(card.get("badge"), 0)
		c.blocks(card.get("blocks"), 0)
	}
}

// Only the card can link to a view. Matching the source and key at compile
// time lets Named use the exact row that produced the visible action.
func (c *compiler) link(on, each, key *node, depth int) {
	if c.views == nil || depth != 0 {
		c.fail("actions require a top-level card source")
		return
	}
	click := on.get("click")
	if !c.fields(on, "click", "") || !c.fields(click, "view label", "") {
		return
	}
	label := click.get("label").str()
	v := c.views.get(click.get("view").str())
	if strings.TrimSpace(label) == "" || len(label) > 256 || v == nil || v.get("each").str() != each.str() || v.get("key").str() != key.str() {
		c.fail("invalid click label or mismatched view source")
	}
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
	summary bool
	message bool
	err     error
	nodes   int
	views   *node
	buttons map[string]bool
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
		case "bold", "italic", "strike", "underline", "code", "expanded", "collapsed", "collapseTools", "exists", "nonBlank":
			if _, ok := v.scalar.(bool); !ok {
				c.fail(k + " must be boolean")
			}
		case "tone":
			if !oneOf(v.str(), "default muted dim accent success warning danger") {
				c.fail("invalid tone")
			}
		case "max_lines", "max_rows", "tail":
			x, ok := v.integer()
			if !ok || x < 1 || x > 65536 || k != "max_lines" && x > maxRows {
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
		c.fail("usage and transcript extraction cannot depend on arguments")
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
	if !c.fields(n, "path", "eq ne in exists nonBlank") || len(n.obj) != 2 {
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
		if !c.fields(v, "countBy key", styles+" missing when") {
			return
		}
		c.condition(v.get("when"), depth)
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
		if c.summary && depth == 0 {
			c.fail("summary timers require a row")
		}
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
		c.condition(b.get("when"), depth)
		switch b.get("kind").str() {
		case "button":
			if !c.fields(b, "kind key on", "when label") {
				return
			}
			key := b.get("key").str()
			if !identifier.MatchString(key) || c.buttons[key] {
				c.fail("invalid or duplicate button key")
				return
			}
			if c.buttons == nil {
				c.buttons = make(map[string]bool)
			}
			c.buttons[key] = true
			if label := b.get("label"); label != nil {
				if strings.TrimSpace(label.str()) == "" || len(label.str()) > 256 {
					c.fail("invalid button label")
					return
				}
				// A visible button label is also its accessible name by default.
				click := b.get("on").get("click")
				if click != nil && click.obj != nil && click.get("label") == nil {
					click.obj["label"] = label
				}
			}
			c.link(b.get("on"), nil, nil, depth)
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
			if c.summary && b.get("collapsed") != nil {
				c.fail("summary sections cannot be collapsible")
			}
			if c.fields(b, "kind title blocks", "when collapsed") {
				c.value(b.get("title"), depth)
				c.blocks(b.get("blocks"), depth)
			}
		case "list":
			if depth >= 2 {
				c.fail("more than two list levels")
				return
			}
			if !c.fields(b, "kind each row", "when max_rows tail") {
				return
			}
			if b.get("tail") != nil && b.get("max_rows") != nil {
				c.fail("choose tail or max_rows")
				return
			}
			c.path(b.get("each"), depth)
			row := b.get("row")
			if c.summary && (row.get("key") != nil || row.get("collapsed") != nil) {
				c.fail("summary rows cannot be interactive")
			}
			if !c.fields(row, "", "spans meta marker markerLabel hint blocks when key on collapsed") {
				return
			}
			if row.flag("collapsed") && (row.get("spans") == nil || row.get("on") != nil) {
				c.fail("collapsed row requires spans and cannot have a click action")
				return
			}
			c.condition(row.get("when"), depth+1)
			for _, k := range []string{"spans", "meta", "marker", "markerLabel", "hint"} {
				c.value(row.get(k), depth+1)
			}
			c.blocks(row.get("blocks"), depth+1)
			if key := row.get("key"); key != nil {
				c.relative(key)
			}
			if on := row.get("on"); on != nil {
				c.link(on, b.get("each"), row.get("key"), depth)
			}
		default:
			c.fail("invalid block kind")
		}
	}
}
