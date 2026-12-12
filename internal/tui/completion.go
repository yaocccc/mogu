package tui

import (
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

// completion is the inline popup above the editor for "/command" and
// "@file". File candidates come from the daemon (fs.files: by session, or by
// cwd for a draft); responses for a superseded query are dropped by version.
type completion struct {
	kind       byte // '/', '@' or 0
	start, end int  // rune range replaced on accept
	query      string
	items      []compItem
	index      int
	version    uint64
	dismissed  string // editor text at which the user pressed Esc
	waiting    bool
}

type compItem struct{ insert, label, detail string }

type fileQuery struct {
	gen     uint64
	tab     int
	session string // "" for a draft, which queries by cwd
	cwd     string
	version uint64
	query   string
}

const maxCompletionRows = 6

func (c *completion) visible() bool { return c.kind != 0 && (len(c.items) > 0 || c.waiting) }

// fuzzyScore ranks exact, prefix, substring, then subsequence matches.
func fuzzyScore(value, query string) (int, bool) {
	value, query = strings.ToLower(value), strings.ToLower(query)
	switch {
	case query == "" || value == query:
		return 0, true
	case strings.HasPrefix(value, query):
		return 1_000_000 + len(value), true
	case strings.Contains(value, query):
		return 2_000_000 + strings.Index(value, query) + len(value), true
	}
	at := 0
	needle := []rune(query)
	for _, r := range value {
		if at < len(needle) && r == needle[at] {
			at++
		}
	}
	return 3_000_000 + len(value), at == len(needle)
}

// mention finds an @token ending at the caret (rune offsets).
func mention(text string, cursor int) (start int, query string, ok bool) {
	r := []rune(text)
	cursor = max(0, min(cursor, len(r)))
	i := cursor
	for i > 0 && !unicode.IsSpace(r[i-1]) {
		i--
	}
	// i == cursor: the caret sits before the token ("a |@b"), not in it.
	if i >= cursor || r[i] != '@' {
		return 0, "", false
	}
	return i, string(r[i+1 : cursor]), true
}

// updateCompletion recomputes the popup after the editor changed.
func (m *Model) updateCompletion(t *tab) tea.Cmd {
	value := t.editor.Value()
	if value == t.comp.dismissed && value != "" {
		return nil
	}
	t.comp.dismissed = ""
	cursor := t.editor.CursorOffset()
	r := []rune(value)
	if len(r) > 0 && r[0] == '/' && !strings.ContainsAny(string(r[:min(cursor, len(r))]), " \n\t") {
		end := len(r)
		if i := strings.IndexAny(value, " \n\t"); i >= 0 {
			end = len([]rune(value[:i]))
		}
		query := string(r[1:min(cursor, end)])
		t.comp = completion{kind: '/', start: 0, end: end, query: query, items: m.slashItems(t, query)}
		return m.loadCommands(t)
	}
	if start, query, ok := mention(value, cursor); ok {
		if t.comp.kind == '@' && t.comp.query == query && t.comp.start == start {
			t.comp.end = cursor
			return nil
		}
		m.popupVersion++ // model-wide, so a reset tab can never reuse a version
		t.comp = completion{kind: '@', start: start, end: cursor, query: query, items: t.comp.items, version: m.popupVersion, waiting: true}
		q := fileQuery{gen: m.generation, tab: t.id, session: t.session, cwd: t.cwd, version: t.comp.version, query: query}
		return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return q })
	}
	t.comp = completion{}
	return nil
}

func (m *Model) slashItems(t *tab, query string) []compItem {
	type scored struct {
		compItem
		score int
	}
	var found []scored
	seen := map[string]bool{}
	add := func(name, detail string) {
		if seen[name] {
			return
		}
		seen[name] = true
		if s, ok := fuzzyScore(name, query); ok {
			found = append(found, scored{compItem{insert: "/" + name + " ", label: "/" + name, detail: detail}, s})
		}
	}
	for _, c := range allBuiltins {
		if !m.routes && routeOnlyCommand(c.name) {
			continue
		}
		if c.name == "fast" || c.name == "ultrafast" {
			r, _ := m.selectedRoute(t)
			if !slices.Contains(r.Speeds, c.name) {
				continue
			}
		}
		add(c.name, strings.TrimSpace(m.say(c.args)+"  "+m.say(c.help)))
	}
	for _, c := range t.offlineCommands() {
		d := c.Description
		if c.Source != "" {
			d = "[" + c.Source + "] " + d
		}
		add(c.Name, d)
	}
	// Ties keep table order: built-ins first, most useful first.
	sort.SliceStable(found, func(i, j int) bool { return found[i].score < found[j].score })
	out := make([]compItem, 0, len(found))
	for _, f := range found {
		out = append(out, f.compItem)
	}
	return out
}

// loadCommands fetches session.commands once per live session. It never
// starts Pi for a cold session: the daemon would treat it as a write.
func (m *Model) loadCommands(t *tab) tea.Cmd {
	if m.routes && (t.meta().File == "" || t.meta().ActiveRoute != "" && t.meta().SelectedRoute != t.meta().ActiveRoute) {
		return nil
	}
	if t.session == "" || t != m.cur || !t.ready || t.commandsLoaded || t.commandsLoading || t.meta().Phase != proto.PhaseLive {
		return nil
	}
	t.commandsLoading = true
	return m.call(request{method: proto.MethodSessionCommands, session: t.session, tab: t.id}, proto.SessionRef{Session: t.session})
}

func (m *Model) queryFiles(q fileQuery) tea.Cmd {
	t := m.byID(q.tab)
	if q.gen != m.generation || t == nil || t.session != q.session || t.comp.kind != '@' || t.comp.version != q.version {
		return nil
	}
	// A draft has no session yet: search its project directory instead of
	// creating a session just for completion.
	p := proto.FSFilesParams{Session: q.session, Query: q.query, Limit: 50}
	if q.session == "" {
		p.Cwd = q.cwd
	}
	return m.call(request{method: proto.MethodFSFiles, session: q.session, tab: q.tab, version: q.version}, p)
}

func (m *Model) filesReady(r request, v proto.FSFilesResult) {
	t := m.requestTab(r)
	if t == nil || t.session != r.session || t.comp.kind != '@' || t.comp.version != r.version {
		return // superseded by newer typing
	}
	t.comp.waiting = false
	t.comp.items = nil
	for _, f := range v.Files {
		ref := "@" + f
		if strings.IndexFunc(f, unicode.IsSpace) >= 0 || strings.ContainsAny(f, "\"'\\") {
			ref = "@\"" + strings.ReplaceAll(strings.ReplaceAll(f, "\\", "\\\\"), "\"", "\\\"") + "\""
		}
		detail := m.tr("file", "文件")
		if strings.HasSuffix(f, "/") {
			detail = m.tr("directory", "目录")
		} else {
			ref += " "
		}
		t.comp.items = append(t.comp.items, compItem{insert: ref, label: f, detail: detail})
	}
	t.comp.index = min(t.comp.index, max(0, len(t.comp.items)-1))
}

// completionKey handles navigation while the popup is visible.
func (m *Model) completionKey(t *tab, ch string) (tea.Cmd, bool) {
	c := &t.comp
	if !c.visible() {
		return nil, false
	}
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	n := len(c.items)
	switch {
	case match("tui.select.cancel"):
		c.dismissed = t.editor.Value()
		c.kind, c.items = 0, nil
		return nil, true
	case match("tui.select.up") && n > 0:
		c.index = (c.index - 1 + n) % n
		return nil, true
	case match("tui.select.down") && n > 0:
		c.index = (c.index + 1) % n
		return nil, true
	case (match("tui.input.tab") || match("tui.input.submit")) && n > 0:
		item := c.items[min(c.index, n-1)]
		// Enter on an already complete slash command submits it.
		if match("tui.input.submit") && c.kind == '/' && strings.TrimSpace(t.editor.Value()) == strings.TrimSpace(item.insert) {
			return nil, false
		}
		insert := item.insert
		if c.kind == '/' {
			if _, builtin := findBuiltin(strings.TrimPrefix(item.label, "/")); builtin && match("tui.input.submit") {
				if cmd := findCommandArgs(item.label); cmd == "" {
					t.editor.SetValue(strings.TrimSpace(insert))
					return m.send(false), true
				}
			}
		}
		t.editor.CompleteRange(c.start, c.end, insert, len([]rune(insert)))
		return m.updateCompletion(t), true
	}
	return nil, false
}

// acceptCompletion inserts the highlighted item (mouse or Tab).
func (m *Model) acceptCompletion(t *tab) tea.Cmd {
	c := &t.comp
	if len(c.items) == 0 {
		return nil
	}
	item := c.items[min(max(0, c.index), len(c.items)-1)]
	t.editor.CompleteRange(c.start, c.end, item.insert, len([]rune(item.insert)))
	return m.updateCompletion(t)
}

func findCommandArgs(label string) string {
	c, _ := findBuiltin(strings.TrimPrefix(label, "/"))
	return c.args.en
}
