package tui

import (
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	paths []string // raw daemon order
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
	if cursor <= 0 || !strings.Contains(text, "@") {
		return 0, "", false
	}
	end, runes := len(text), 0
	for i := range text {
		if runes == cursor {
			end = i
			break
		}
		runes++
	}
	begin, tokenRunes := end, 0
	for begin > 0 {
		r, sz := utf8.DecodeLastRuneInString(text[:begin])
		if unicode.IsSpace(r) {
			break
		}
		begin -= sz
		tokenRunes++
	}
	if begin == end || text[begin] != '@' {
		return 0, "", false
	}
	return runes - tokenRunes, strings.Clone(text[begin+1 : end]), true
}

// updateCompletion recomputes the popup after the editor changed.
func (m *Model) updateCompletion(t *tab) tea.Cmd {
	value, cursor := t.editor.ValueAndCursor()
	if value == t.comp.dismissed && value != "" {
		return nil
	}
	t.comp.dismissed = ""
	if cursor > 0 && strings.HasPrefix(value, "/") {
		command := value
		if i := strings.IndexAny(value, " \n\t"); i >= 0 {
			command = value[:i]
		}
		if r := []rune(command); cursor <= len(r) {
			query := string(r[1:cursor])
			t.comp = completion{kind: '/', end: len(r), query: query, items: m.slashItems(t, query)}
			if strings.HasPrefix(query, pluginPrefix) {
				return nil
			}
			return m.loadCommands(t)
		}
	}
	if start, query, ok := mention(value, cursor); ok && m.conn != nil && (t.session != "" || t.draftOnly()) {
		// Only the same mention in the same place may keep its answer.
		same := t.comp.kind == '@' && t.comp.start == start && t.comp.scope == m.fileScope(t)
		if same && t.comp.query == query {
			t.comp.end = cursor
			return nil
		}
		m.popupVersion++ // model-wide, so a reset tab can never reuse a version
		c := completion{kind: '@', start: start, end: cursor, query: query, version: m.popupVersion, scope: m.fileScope(t)}
		if same {
			// Only a complete answer can supply candidates for new input.
			c.files = t.comp.files
		}
		if c.files.ok && strings.HasPrefix(query, c.files.query) {
			c.items = m.fileItems(filematch.Rank(c.files.paths, query))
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
	a := t.actions()
	for _, c := range m.builtinCommands() {
		c, ok := c.listing(a)
		if !ok {
			seen[c.name] = true // a native name cannot override a reserved command
			continue
		}
		add(c.name, strings.TrimSpace(m.say(c.args)+"  "+m.say(c.help)))
	}
	prefixed := strings.HasPrefix(query, pluginPrefix)
	for _, name := range m.info.PluginCommands {
		if m.pluginNames[name].target != name || name == "" {
			continue
		}
		id, short, _ := strings.Cut(name, ".")
		switch {
		case prefixed:
			name = pluginPrefix + name
		case m.pluginNames[short].target == name && !strings.Contains(query, "."):
			name = short
		}
		add(name, m.tr("Daemon plugin", "daemon 插件")+" · "+id)
	}
	for _, c := range t.offlineCommands() {
		if _, reserved := m.pluginNames[c.Name]; reserved || strings.HasPrefix(c.Name, pluginPrefix) || prefixed {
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

// A preview is scoped to an available instance and its actual checkout.
// It never substitutes for the owner grant on an existing session.
func (m *Model) commandPreview(t *tab) proto.CommandsPreviewParams {
	var none proto.CommandsPreviewParams
	s := &t.snapshot.Meta
	if m.conn == nil || t.cwd == "" || !t.draftOnly() && (!t.writableOwner() ||
		s.Phase != proto.PhaseCold || !s.Actions.Commands || s.Hidden || s.Cwd != t.cwd) {
		return none
	}
	r, _ := m.nextRoute(t)
	if !r.Available || !r.CommandPreview || r.BackendID == "" || !t.draftOnly() && r.BackendID != s.Source {
		return none
	}
	return proto.CommandsPreviewParams{BackendID: r.BackendID, Cwd: t.cwd}
}

// Refresh open lists on route, catalog or cold grant changes, but don't
// launch a process just because the user browsed projects or models.
func (m *Model) syncCommandPreview(t *tab) tea.Cmd {
	if t.actions().Commands || t.creating {
		return nil
	}
	if t.owner.preview.BackendID != "" && t.owner.preview != m.commandPreview(t) {
		t.retireCommands()
		m.refreshSlash(t)
	}
	if t != m.cur || t.owner.wake != nil || t.commandsLoaded || t.commandsLoading ||
		(t.comp.kind != '/' || strings.HasPrefix(t.comp.query, pluginPrefix)) && m.findPopup("help") == nil {
		return nil
	}
	v := m.commandPreview(t)
	if v.BackendID == "" {
		return nil
	}
	t.owner.preview, t.commandsLoading = v, true
	return m.call(request{method: proto.MethodCommandsPreview, session: t.session, tab: t.id, version: t.owner.commands}, v)
}

func (m *Model) loadCommands(t *tab) tea.Cmd {
	if !t.actions().Commands {
		return m.syncCommandPreview(t)
	}
	if t != m.cur || m.conn == nil || t.owner.wake != nil || t.commandsLoaded || t.commandsLoading {
		return nil
	}
	t.commandsLoading = true
	return m.call(request{method: proto.MethodSessionCommands, session: t.session, tab: t.id, version: t.owner.commands},
		proto.SessionRef{Session: t.session, Target: t.actionTarget()})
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
		t.comp.files = fileCache{ok: true, query: t.comp.query, paths: v.Files}
	}
}

func (m *Model) fileScope(t *tab) fileScope {
	return fileScope{gen: m.generation, session: t.session, cwd: t.cwd}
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
	case match("tui.input.tab") || match("tui.input.submit"):
		if c.waiting {
			return nil, true // Do not submit the draft or move focus while finding files.
		}
		item := c.items[min(c.index, n-1)]
		// Enter on an already complete command submits it. Let slash handle
		// an ambiguous or unloaded name instead of picking a fuzzy match.
		if match("tui.input.submit") && c.kind == '/' {
			value := t.editor.Value()
			if (c.query == "fork" || c.query == "compact" || c.query == "handoff") && hasCommandToken(value, "/"+c.query) {
				return nil, false // never substitute a fuzzy match for a disabled action
			}
			if _, known := m.pluginNames[c.query]; (known || c.query == summaryCommand.name) && c.index == 0 && value == "/"+c.query {
				return nil, false
			}
			if strings.TrimSpace(value) == strings.TrimSpace(item.insert) {
				return nil, false
			}
			if cmd, builtin := m.findBuiltin(strings.TrimPrefix(item.label, "/")); builtin && cmd.args.en == "" {
				if value != "/"+c.query {
					// The caret may be before pasted arguments. Never replace the whole draft.
					if hasCommandToken(value, item.label) {
						return nil, false
					}
					if item.label == "/worktree" {
						return m.warn(m.tr("Use /worktree without arguments · input kept", "请单独使用 /worktree · 输入已保留")), true
					}
					return m.acceptCompletion(t), true
				}
				t.setDraft(strings.TrimSpace(item.insert))
				return m.send(), true
			}
		}
		return m.acceptCompletion(t), true
	}
	return nil, false
}

// acceptCompletion inserts the highlighted item (mouse or Tab).
func (m *Model) acceptCompletion(t *tab) tea.Cmd {
	c := &t.comp
	if len(c.items) == 0 || c.kind == '@' && c.scope != m.fileScope(t) {
		return nil
	}
	item := c.items[min(max(0, c.index), len(c.items)-1)]
	t.editor.CompleteRange(c.start, c.end, item.insert, len([]rune(item.insert)))
	return m.updateCompletion(t)
}

func hasCommandToken(value, cmd string) bool {
	if !strings.HasPrefix(value, cmd) {
		return false
	}
	if len(value) == len(cmd) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(value[len(cmd):])
	return unicode.IsSpace(r)
}
