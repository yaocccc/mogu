package tui

import (
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/filematch"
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
	scope      fileScope // where an "@" popup searches
	files      fileCache
}

// fileScope is what an @file answer depends on besides the query.
type fileScope struct {
	gen          uint64
	session, cwd string
}

// fileCache keeps one complete fs.files answer for the current mention, so
// typing further narrows it locally instead of asking the daemon again.
type fileCache struct {
	ok    bool
	query string   // the query it answered; valid for extensions of it
	files []string // raw daemon order
	fuzzy bool     // the daemon matched fuzzily (an older one matches substrings)
}

// fileLimit is the fs.files limit; a full page may be truncated.
const fileLimit = 50

type compItem struct{ insert, label, detail string }

type fileQuery struct {
	gen     uint64
	tab     int
	session string // "" for a draft, which queries by cwd
	cwd     string
	version uint64
	query   string
}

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
		if strings.HasPrefix(query, pluginPrefix) {
			return nil
		}
		return m.loadCommands(t)
	}
	if start, query, ok := mention(value, cursor); ok {
		// Only the same mention in the same place may keep its answer.
		same := t.comp.kind == '@' && t.comp.start == start && t.comp.scope == m.fileScope(t)
		if same && t.comp.query == query {
			t.comp.end = cursor
			return nil
		}
		m.popupVersion++ // model-wide, so a reset tab can never reuse a version
		c := completion{kind: '@', start: start, end: cursor, query: query, version: m.popupVersion, scope: m.fileScope(t)}
		if same {
			c.items, c.files = t.comp.items, t.comp.files
		}
		if c.files.ok && strings.HasPrefix(query, c.files.query) {
			c.items = m.fileItems(c.files.match(query))
			t.comp = c
			return nil
		}
		c.waiting = true
		t.comp = c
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
	legacy := strings.HasPrefix(query, pluginPrefix)
	for _, name := range m.info.PluginCommands {
		if m.pluginNames[name].target != name || name == "" {
			continue
		}
		id, short, _ := strings.Cut(name, ".")
		switch {
		case legacy:
			name = pluginPrefix + name
		case m.pluginNames[short].target == name && !strings.Contains(query, "."):
			name = short
		}
		add(name, m.tr("Daemon plugin", "daemon 插件")+" · "+id)
	}
	for _, c := range t.offlineCommands() {
		if _, reserved := m.pluginNames[c.Name]; reserved || strings.HasPrefix(c.Name, pluginPrefix) || legacy {
			continue
		}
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
	if q.gen != m.generation || t == nil || t.session != q.session || q.session == "" && t.cwd != q.cwd ||
		t.comp.kind != '@' || t.comp.version != q.version {
		return nil
	}
	// A draft has no session yet: search its project directory instead of
	// creating a session just for completion.
	p := proto.FSFilesParams{Session: q.session, Query: q.query, Limit: fileLimit, Fuzzy: true}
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
	if t.comp.scope != m.fileScope(t) { // the tab moved on (cwd, connection) meanwhile
		t.comp.items = nil
		return
	}
	t.comp.items = m.fileItems(v.Files)
	t.comp.index = min(t.comp.index, max(0, len(t.comp.items)-1))
	if len(v.Files) < fileLimit { // a full page may hide matches of a longer query
		t.comp.files = fileCache{ok: true, query: t.comp.query, files: v.Files, fuzzy: v.Fuzzy}
	}
}

// match narrows the cached answer the way the daemon that sent it matches.
func (c fileCache) match(query string) []string {
	if c.fuzzy {
		return filematch.Rank(c.files, query)
	}
	return matchFiles(c.files, query)
}

func (m *Model) fileScope(t *tab) fileScope {
	return fileScope{gen: m.generation, session: t.session, cwd: t.cwd}
}

// matchFiles filters like an older daemon's fs.files: a case-insensitive
// substring of the path without a directory's trailing slash, in order.
func matchFiles(files []string, query string) []string {
	q := strings.ToLower(query)
	var out []string
	for _, f := range files {
		if strings.Contains(strings.ToLower(strings.TrimSuffix(f, "/")), q) {
			out = append(out, f)
		}
	}
	return out
}

func (m *Model) fileItems(files []string) []compItem {
	var items []compItem
	for _, f := range files {
		ref := mentionPath(f)
		detail := m.tr("file", "文件")
		if strings.HasSuffix(f, "/") {
			detail = m.tr("directory", "目录")
		} else {
			ref += " "
		}
		items = append(items, compItem{insert: ref, label: f, detail: detail})
	}
	return items
}

// completionKey handles navigation while the popup is visible.
func (m *Model) completionKey(t *tab, ch string) (tea.Cmd, bool) {
	c := &t.comp
	if !c.visible() {
		return nil, false
	}
	match := m.opts.Keys.Matcher(ch)
	n := len(c.items)
	switch step := selectionStep(match); {
	case match("tui.select.cancel"):
		c.dismissed = t.editor.Value()
		c.kind, c.items = 0, nil
		return nil, true
	case step != 0 && n > 0:
		c.index = (c.index + step + n) % n
		return nil, true
	case (match("tui.input.tab") || match("tui.input.submit")) && n > 0:
		item := c.items[min(c.index, n-1)]
		// Enter on an already complete command submits it. Let slash handle
		// an ambiguous or unloaded name instead of picking a fuzzy match.
		if match("tui.input.submit") && c.kind == '/' {
			if _, known := m.pluginNames[c.query]; known && c.index == 0 && t.editor.Value() == "/"+c.query {
				return nil, false
			}
			if strings.TrimSpace(t.editor.Value()) == strings.TrimSpace(item.insert) {
				return nil, false
			}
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
