package tui

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestResumeRetainedChild(t *testing.T) {
	m, d := modelFixture(t)
	child := proto.SessionSummary{LogicalID: "kept", DelegatedBy: "deleted", Title: "Retained review", Cwd: m.opts.Cwd}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{child}, Total: 1}, nil))
	drain(t, m, m.openResume(true))
	wantPages(t, d, proto.SessionsListParams{})
	mustContain(t, m, child.Title)
	press(t, m, key(tea.KeyEnter))
	got := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen)
	sub := nextParams[proto.SessionRef](t, d, proto.MethodSessionSubscribe)
	require.That(t, got.LogicalID == child.LogicalID && sub.Session == child.LogicalID && m.cur.parentID() == child.DelegatedBy, got, sub, m.cur.parentID())
	for _, f := range queued(d) {
		require.That(t, f.Method == proto.MethodSessionModels || f.Method == proto.MethodSessionCommands, f.Method)
	}
}

func TestResumeBackendScopes(t *testing.T) {
	m, d := modelFixture(t)
	m.previews[m.cur.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "archived", BackendName: "Pi", RouteID: "one"},
		{BackendID: "archived", BackendName: "Pi", RouteID: "two"},
		{BackendID: "all", BackendName: "Pi", RouteID: "other"},
	}}
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		switch {
		case q.ProjectCwd != "":
			return proto.SessionsListResult{
				Discovery: []proto.ScanStatus{{Instance: "all"}, {Instance: "project"}, {Instance: ""}},
				Sessions:  []proto.SessionSummary{{Source: "mixed"}, {Source: "old"}, {Source: ""}},
			}, nil
		case q.Hidden:
			return proto.SessionsListResult{Sessions: []proto.SessionSummary{{Source: "archived", Title: "find hidden"}}}, nil
		case q.Source == "":
			return proto.SessionsListResult{Total: 2, Next: "more", Sessions: []proto.SessionSummary{
				{LogicalID: "else", Source: "all", Title: "find wrong"},
			}}, nil
		default:
			return proto.SessionsListResult{Total: 2, Sessions: []proto.SessionSummary{
				{LogicalID: "right", Source: "archived", Title: "find right", Cwd: "/elsewhere"},
				{LogicalID: "unknown", Source: "mixed", Title: "find mixed"},
			}}, nil
		}
	})
	press(t, m, key('r', tea.ModCtrl))
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd})
	p := m.top()
	filters := m.resumeFilters(p)
	want := []pickerFilter{{"backend:archived", "Pi (archived)"}, {"backend:all", "Pi (all)"}, {"backend:project", "project"}, {"backend:old", "old"}}
	require.That(t, len(filters) == 3+len(want) && slices.Equal(filters[3:], want), filters)
	p.edit.SetValue("find")
	press(t, m, key(tea.KeyTab), key(tea.KeyTab))
	wantPages(t, d, proto.SessionsListParams{Query: "find"}, proto.SessionsListParams{Hidden: true, Query: "find"})
	mustContain(t, m, "find hidden")
	old := request{version: p.version, cursor: "stale"}
	press(t, m, key(tea.KeyTab))
	backend := proto.SessionsListParams{Source: "archived", Query: "find"}
	wantPages(t, d, backend)
	drain(t, m, m.resumeReady(old, proto.SessionsListResult{Next: "stale", Discovery: []proto.ScanStatus{{Instance: "stale"}}}))
	noQueuedRequest(t, d)
	mustContain(t, m, "find right", "/elsewhere")
	mustNotContain(t, m, "find wrong", "find mixed", "find hidden")
	require.That(t, p.resumeBackend == "archived" && !p.hidden && p.edit.Value() == "find" && len(p.options) == 1, p.options)
	drain(t, m, m.refreshResume())
	wantPages(t, d, backend)
	require.That(t, slices.Equal(m.resumeFilters(p), filters) && p.resumeBackend == "archived" && len(p.options) == 1, m.resumeFilters(p))
	press(t, m, key(tea.KeyTab, tea.ModShift))
	wantPages(t, d, proto.SessionsListParams{Hidden: true, Query: "find"})
	require.That(t, p.hidden && p.resumeBackend == "" && p.edit.Value() == "find", p.resumeFilter())
	require.That(t, slices.Equal(m.resumeFilters(p), filters), "scope lost its discovered backend tabs")
}

func TestResumeBackendOverflow(t *testing.T) {
	m, _ := modelFixture(t)
	m.previews[m.cur.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{{BackendID: "just-one", BackendName: strings.Repeat("长", 60)}, {BackendID: "second", BackendName: "Codex"}}}
	m.update(tea.WindowSizeMsg{Width: 40, Height: 22})
	drain(t, m, m.openResume(false))
	p := m.top()
	screen(m)
	box := m.lay.popup
	for i := 0; i < 4 && p.resumeBackend == ""; i++ {
		g := m.lay.popup
		last := g.filters[len(g.filters)-1]
		require.That(t, last.label == "›" && last.x+last.width <= g.w-4, g.filters)
		drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + g.x + 2 + last.x, Y: g.y + 1, Button: tea.MouseLeft}))
		screen(m)
	}
	g := m.lay.popup
	require.That(t, p.resumeBackend == "just-one" && g.w == box.w && g.h == box.h && g.editY == 3, g.filters)
	row := m.filterRow(g.filters, p.resumeFilter(), -1)
	require.That(t, strings.Contains(row, "长") && !strings.Contains(row, "│") && ansi.StringWidth(row) <= g.w-4 && g.filters[0].label == "‹", row)
	drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + g.x + 2, Y: g.y + 1, Button: tea.MouseLeft}))
	require.That(t, p.hidden, "cannot click back to archive")
}

func TestResumeBackendPagingStops(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		return proto.SessionsListResult{Discovery: []proto.ScanStatus{{Instance: "other"}, {Instance: "solo"}}, Next: q.Cursor + "x"}, nil
	})
	openProjectResume(t, m, d)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	p := m.top()
	require.That(t, p.resumeBackend == "solo" && p.nextPage != "" && len(p.options) == 1 && p.options[0].disabled, p.options)
	mustContain(t, m, m.tr("Scroll down", "向下滚动"))
	mustNotContain(t, m, "^L", "Ctrl+")
	mustNotContain(t, m, "没有历史会话")
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{{Source: "solo", Title: "found"}}}, nil))
	press(t, m, key(tea.KeyDown))
	require.That(t, len(p.options) == 1 && p.options[0].label == "found", p.options)

	// A broken cursor must not trigger a continuous loop or allow scrolling
	// to append the same page a second time.
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		result := proto.SessionsListResult{Next: "same"}
		if q.Cursor != "" {
			result.Sessions = []proto.SessionSummary{{Source: "solo", Title: "once"}}
		}
		return result, nil
	})
	drain(t, m, m.refreshResume())
	require.That(t, p.nextPage == "same" && len(p.options) == 1 && p.options[0].disabled)
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	require.That(t, p.nextPage == "" && len(p.options) == 1 && p.options[0].label == "once", p.options)
}

// A single backend instance, however many routes or sources name it, adds no
// filter; a second distinct instance adds both.
func TestResumeSingleBackend(t *testing.T) {
	m, d := modelFixture(t)
	m.previews[m.cur.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "pi", BackendName: "Pi", RouteID: "one"},
		{BackendID: "pi", BackendName: "Pi", RouteID: "two"},
	}}
	list := proto.SessionsListResult{
		Discovery: []proto.ScanStatus{{Instance: "pi"}, {Instance: ""}},
		Sessions:  []proto.SessionSummary{{Source: "pi"}, {Source: "mixed"}, {Source: ""}},
	}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) { return list, nil })
	p := openProjectResume(t, m, d)
	ids := func() (out []string) {
		for _, f := range m.resumeFilters(p) {
			out = append(out, f.id)
		}
		return out
	}
	require.That(t, slices.Equal(ids(), []string{"project", "all", "archived"}), ids())
	tabs := m.filterRow(m.resumeTabs(p, 68), p.resumeFilter(), -1)
	require.That(t, !strings.Contains(tabs, "│"), tabs)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, p.hidden && p.resumeBackend == "", p.resumeFilter())
	press(t, m, key(tea.KeyTab))
	require.That(t, !p.hidden && !p.scopeAll && p.resumeBackend == "", p.resumeFilter())

	list.Sessions = append(list.Sessions, proto.SessionSummary{Source: "codex"})
	drain(t, m, m.refreshResume())
	require.That(t, slices.Equal(ids(), []string{"project", "all", "archived", "backend:pi", "backend:codex"}), ids())
}

func TestResumeLayout(t *testing.T) {
	m, d := modelFixture(t)
	m.previews[m.cur.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "pi", BackendName: "Pi"}, {BackendID: "codex", BackendName: "Codex"},
	}}
	m.update(tea.WindowSizeMsg{Width: 64, Height: 32})
	now := time.Now()
	rows := []proto.SessionSummary{
		{LogicalID: "s1", Title: "会话归档功能", Source: "pi", Session: "1", Status: proto.StatusWorking},
		{LogicalID: "s2", Title: "Todos 展示优化", Source: "codex", Session: "2", Status: proto.StatusWorking},
		{LogicalID: "s3", Title: "Web与TUI设置重构", Source: "pi", Session: "3", Status: proto.StatusIdle},
		{LogicalID: "s4", Title: "TUI消息区界面优化", Source: "pi"},
		{LogicalID: "s5", Title: "项目测试耗时", Source: "codex"},
		{LogicalID: "s6", Title: "插件通知与职责优化", Source: "pi"},
		{LogicalID: "s7", Title: "WebUI界面优化", Source: "pi"},
		{LogicalID: "s8", Title: "Lua插件直发Webhook", Source: "codex"},
	}
	for i := range rows {
		rows[i].Modified = now.Add(-time.Duration(i+1) * time.Minute).UnixMilli()
	}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: rows}, nil))
	openProjectResume(t, m, d)
	box := strings.Split(m.View().Content, "\n")
	g := m.lay.popup
	box = box[g.y : g.y+g.h]
	for i, s := range box {
		x := g.x + m.lay.mainX
		box[i] = ansi.Strip(ansi.Cut(s, x, x+g.w))
	}
	require.That(t, strings.Contains(box[1], "已归档  │  Pi") && strings.Contains(box[1], "Codex"), box[1])
	require.That(t, strings.Count(box[1], "│") == 3, box[1]) // two frame edges, one divider
	for i, s := range rows {
		row := box[g.optionY+i]
		prefix := "│   "
		if i == 0 {
			prefix = "│ ▎ "
		}
		require.That(t, strings.HasPrefix(row, prefix+s.Title), row)
		for _, hidden := range []string{"●", "pi", "codex", "working", "idle"} {
			require.That(t, !strings.Contains(row, hidden), row)
		}
	}
	// The divider and both margins are not part of either adjacent hit area.
	pi := g.filters[3]
	for x := pi.x - 3; x < pi.x; x++ {
		drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + g.x + 2 + x, Y: g.y + 1, Button: tea.MouseLeft}))
		noQueuedRequest(t, d)
	}
	drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + g.x + 2 + pi.x, Y: g.y + 1, Button: tea.MouseLeft}))
	wantPages(t, d, proto.SessionsListParams{Source: "pi"})
	require.That(t, m.top().resumeBackend == "pi", m.top().resumeFilter())
}

func TestResumeRowStyle(t *testing.T) {
	m, d := modelFixture(t)
	m.cur.logicalID = "viewing"
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{
			{LogicalID: "first", Title: "First \x1b[31mred"},
			{LogicalID: "viewing", Title: "Viewed"},
			{LogicalID: "third", Title: strings.Repeat("long ", 30)},
		}}, nil
	})
	openProjectResume(t, m, d)
	rowOf := func(title string) string {
		for _, r := range strings.Split(m.View().Content, "\n") {
			if strings.Contains(ansi.Strip(r), title) {
				return r
			}
		}
		t.Fatalf("no row %q:\n%s", title, screen(m))
		return ""
	}
	check := func(cursor, other string) {
		t.Helper()
		on, off := rowOf(cursor), rowOf(other)
		require.Thatf(t, strings.Contains(ansi.Strip(on), "▎ "+cursor) && strings.Contains(on, "\x1b[48;2;57;64;66m"), "cursor row: %q", on)
		require.Thatf(t, !strings.Contains(ansi.Strip(off), "▎") && !strings.Contains(off, "48;2;57;64;66"), "plain row: %q", off)
		require.Thatf(t, strings.Contains(on, paint(cursor, m.opts.Theme.Text)), "title color: %q", on)
	}
	check("First red", "Viewed")
	require.That(t, !strings.Contains(rowOf("First red"), "\x1b[31m"), "unsafe title")
	viewed := ansi.Strip(rowOf("Viewed"))
	require.Thatf(t, strings.Contains(viewed, "✓") && !strings.Contains(ansi.Strip(rowOf("First red")), "✓"), "mark: %q", viewed)
	press(t, m, key(tea.KeyDown))
	check("Viewed", "First red")
	require.That(t, strings.Contains(ansi.Strip(rowOf("Viewed")), "✓"), "mark moved")
	// Truncated rows keep the box width; every row reserves the ✓ column.
	long, view := ansi.Strip(rowOf("long long")), ansi.Strip(rowOf("Viewed"))
	require.Thatf(t, strings.Contains(long, "…") && ansi.StringWidth(long) == ansi.StringWidth(view), "width: %q %q", long, view)
	require.Thatf(t, strings.HasSuffix(strings.TrimRight(long, " │"), "…") && strings.HasPrefix(long[strings.LastIndex(long, "…")+len("…"):], "     │"), "reserved column: %q", long)
	// Two cells of right padding separate ✓ from the border, as in the model picker.
	require.Thatf(t, strings.HasPrefix(view[strings.Index(view, "✓")+len("✓"):], "   │"), "right padding: %q", view)
	help := ansi.Strip(m.View().Content)
	require.Thatf(t, strings.Contains(help, "⏎ 打开   tab 范围   ^R 重命名   ^D 删除   esc 关闭") && !strings.Contains(help, "Del/") && !strings.Contains(help, "F2") && !strings.Contains(help, "Ctrl+"), "help: %s", help)
}

// Unlike expect, consume the very next frame, even in a multi-request action.
func nextParams[T any](t *testing.T, d *fakeDaemon, method string) T {
	t.Helper()
	f := req(t, d)
	require.Thatf(t, f.Method == method, "want %s, got %s %s", method, f.Method, f.Params)
	p, err := decode[T](f.Params)
	require.NoError(t, err)
	return p
}

// Match a full indexed request: a page of twenty or an unpaged ID lookup.
func indexedPage(want proto.SessionsListParams) proto.SessionsListParams {
	want.Indexed = true
	if len(want.LogicalIDs) == 0 {
		want.Limit = 20
	}
	return want
}

func wantList(t *testing.T, d *fakeDaemon, page proto.SessionsListParams) {
	t.Helper()
	got := nextParams[proto.SessionsListParams](t, d, proto.MethodSessionsList)
	want := indexedPage(page)
	require.Thatf(t, reflect.DeepEqual(got, want), "got %+v, want %+v", got, want)
}

func wantPages(t *testing.T, d *fakeDaemon, pages ...proto.SessionsListParams) {
	t.Helper()
	for _, page := range pages {
		wantList(t, d, page)
	}
	noQueuedRequest(t, d)
}

func openProjectResume(t *testing.T, m *Model, d *fakeDaemon) *popup {
	t.Helper()
	drain(t, m, m.openResume(false))
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd})
	return m.top()
}

// Only the timer runs on virtual time. Deliver its message and drain the
// resulting requests outside the bubble: the fixture uses a loopback socket.
func debounced[T resumeSearch | delayedHistory](t *testing.T, start func() tea.Cmd) (msg T) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		cmd := start()
		require.That(t, cmd != nil, "missing debounce")
		v := cmd()
		var ok bool
		msg, ok = v.(T)
		require.Thatf(t, ok && time.Now().After(now), "expected delayed %T, got %T after %v", msg, v, time.Since(now))
	})
	return msg
}

func historyTick(t *testing.T, m *Model) delayedHistory {
	t.Helper()
	return debounced[delayedHistory](t, func() tea.Cmd { return event(m, proto.EventSessionsChanged, struct{}{}) })
}

// The sidebar, directory and picker reads are independent tea.Batch commands.
// Only follow-up page loads care about the order of the returned cursors.
func wantRefresh(t *testing.T, d *fakeDaemon, pages ...proto.SessionsListParams) (cursors []string) {
	t.Helper()
	missing := append([]proto.SessionsListParams{{ByLastUser: true}}, pages...)
	dirs := 0
	for _, f := range queued(d) {
		if f.Method == proto.MethodSessionsDirs {
			dirs++
			continue
		}
		require.That(t, f.Method == proto.MethodSessionsList, f.Method)
		got, err := decode[proto.SessionsListParams](f.Params)
		require.NoError(t, err)
		i := slices.IndexFunc(missing, func(q proto.SessionsListParams) bool { return reflect.DeepEqual(got, indexedPage(q)) })
		require.Thatf(t, i >= 0, "unexpected refresh %+v; remaining %+v", got, missing)
		missing = slices.Delete(missing, i, i+1)
		cursors = append(cursors, got.Cursor)
	}
	require.Thatf(t, dirs == 1 && len(missing) == 0, "%d directory reads, missing pages %+v", dirs, missing)
	return cursors
}

func resumeInput(t *testing.T, m *Model, inputs ...tea.Msg) {
	t.Helper()
	for _, input := range inputs {
		msg := debounced[resumeSearch](t, func() tea.Cmd { return m.update(input) })
		drain(t, m, m.update(msg))
	}
}

// The filter is a search field; times share one right-aligned column before
// the ✓ column and its padding, however long the title or directory.
func TestResumeSearchAndTimeColumn(t *testing.T) {
	m, d := modelFixture(t)
	m.cur.logicalID = "viewing"
	now := time.Now()
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		rows := []proto.SessionSummary{
			{LogicalID: "a", Title: "短", Cwd: "/srv/a", Modified: now.UnixMilli()},
			{LogicalID: "viewing", Title: "中文标题" + strings.Repeat("很长", 30), Cwd: "/srv/" + strings.Repeat("deep/", 20), Modified: now.Add(-3 * time.Hour).UnixMilli()},
			{LogicalID: "c", Title: "Old", Cwd: "/srv/c", Modified: now.Add(-400 * 24 * time.Hour).UnixMilli()},
			{LogicalID: "d", Title: "Timeless"},
		}
		if q.Indexed && q.Cwd == "" && q.ProjectCwd == "" && q.Query != "" {
			rows = slices.DeleteFunc(rows, func(s proto.SessionSummary) bool {
				return !strings.Contains(strings.ToLower(s.Title), q.Query)
			})
		}
		return proto.SessionsListResult{Total: len(rows), Sessions: rows}, nil
	})
	p := openProjectResume(t, m, d)
	press(t, m, key(tea.KeyTab)) // All projects: directories are shown
	wantPages(t, d, proto.SessionsListParams{})
	require.That(t, p.scopeAll, p.resumeFilter())
	for _, width := range []int{100, 60} {
		m.update(tea.WindowSizeMsg{Width: width, Height: 30})
		rows := strings.Split(m.View().Content, "\n")
		rowOf := func(title string) (string, string) {
			for _, r := range rows {
				// A sidebar divider may share the search field's screen row.
				r = ansi.Cut(r, m.lay.paneX, m.lay.paneX+m.lay.paneW)
				if s := ansi.Strip(r); strings.Contains(s, title) && !strings.Contains(s, "─") {
					return r, s
				}
			}
			t.Fatalf("no row %q:\n%s", title, screen(m))
			return "", ""
		}
		// The time's right edge sits at the same column on every row, two
		// cells before the ✓ column (2) and its right padding (2).
		edge := func(title, when string) int {
			_, s := rowOf(title)
			i := strings.Index(s, when+" ")
			require.Thatf(t, i >= 0, "%d: no time %q in %q", width, when, s)
			return ansi.StringWidth(s[:i]) + len(when)
		}
		nowEdge := edge("短", "now")
		require.Thatf(t, edge("中文标题", "3h") == nowEdge && edge("Old", now.Add(-400*24*time.Hour).Format("2006-01-02")) == nowEdge, "%d: time columns differ", width)
		_, viewed := rowOf("中文标题")
		require.Thatf(t, strings.Contains(viewed, "…") && strings.Contains(viewed, "3h ✓   │"), "%d: viewed row: %q", width, viewed)
		_, short := rowOf("短")
		require.Thatf(t, strings.Contains(short, "/srv/a") && strings.Contains(short, "now     │"), "%d: short row: %q", width, short)
		raw, plain := rowOf("Timeless")
		require.Thatf(t, strings.Contains(plain, "Timeless") && !strings.Contains(raw, "\x1b[31m"), "%d: timeless row: %q", width, plain)
		// The plain search field starts at the first cell of the inner frame.
		field, plainField := rowOf(m.tr("Search titles or directories…", "按标题或目录搜索…"))
		require.Thatf(t, strings.Contains(plainField, "│ "+m.tr("Search titles", "按标题")), "%d: field: %q", width, plainField)
		require.Thatf(t, !strings.Contains(field, "🔍") && !strings.Contains(field, "48;2;"), "%d: field style: %q", width, field)
		cur := m.View().Cursor
		require.Thatf(t, cur != nil && m.lay.paneX+ansi.StringWidth(plainField[:strings.Index(plainField, m.tr("Search", "按标题"))]) == cur.X, "%d: cursor %+v in %q", width, cur, plainField)
	}
	// Typing filters on the same field and keeps the scope.
	resumeInput(t, m, key('o'), key('l'), key('d'))
	wantPages(t, d, proto.SessionsListParams{Query: "o"}, proto.SessionsListParams{Query: "ol"}, proto.SessionsListParams{Query: "old"})
	view := screen(m)
	require.Thatf(t, p.scopeAll && strings.Contains(view, "│ old") && strings.Contains(view, "Old") && !strings.Contains(view, "Timeless"), "filter: %s", view)
	// Very narrow: the title survives; the time gives way first.
	m.update(tea.WindowSizeMsg{Width: 26, Height: 30})
	view = screen(m)
	require.Thatf(t, strings.Contains(view, "Old"), "narrow: %s", view)
}

func TestResumeIndexedSearch(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if q.Query != "" {
			// The invisible native ID matched, not the displayed title.
			return proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{{LogicalID: "remote", NativeID: "needle", Title: "Found remotely", Source: "pi"}}}, nil
		}
		return proto.SessionsListResult{Total: 0, TitlesPending: true}, nil
	})
	drain(t, m, m.showResume(true, false, "pi"))
	wantPages(t, d, proto.SessionsListParams{Source: "pi"})
	mustNotContain(t, m, "0/0")
	p := m.top()
	edit := func(value string) resumeSearch {
		p.edit.SetValue(value)
		return debounced[resumeSearch](t, func() tea.Cmd { return m.popupChanged(p) })
	}
	stale := edit("old")
	old := request{version: p.version}
	current := edit(" needle ")
	drain(t, m, m.update(stale))
	drain(t, m, m.resumeReady(old, proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{{Title: "stale"}}}))
	noQueuedRequest(t, d)
	mustContain(t, m, m.tr("Searching…", "搜索中…"))
	drain(t, m, m.update(current))
	wantPages(t, d, proto.SessionsListParams{Source: "pi", Query: "needle"})
	mustContain(t, m, "Found remotely")
	mustNotContain(t, m, "1/1", "stale")
}

func TestResumeProgressDuringChanges(t *testing.T) {
	for _, stage := range []string{"first page", "live archive", "writer exits", "archive pending title", "continuation with archive"} {
		t.Run(stage, func(t *testing.T) {
			m, d := wideFixture(t)
			m.setLanguage("en")
			query := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
			rows := []proto.SessionSummary{{LogicalID: "valid", Title: "Visible"}}
			var cmd tea.Cmd
			if stage == "continuation with archive" {
				owner := proto.SessionSummary{LogicalID: "owner", Title: "Private"}
				m.recent = []proto.SessionSummary{owner}
				drain(t, m, m.acceptLive([]proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}}))
				d.on(proto.MethodSessionsList, fixedReply(recentPage(0, "more"), nil))
				p := openProjectResume(t, m, d)
				p.moveTo(m, 19)
				cmd = m.resumeScrolled(p, 1)
				query.Cursor = "more"
				rows = append(rows, owner)
			} else {
				cmd = m.openResume(false)
				switch stage {
				case "live archive", "writer exits":
					rows = append(rows, proto.SessionSummary{LogicalID: "live", Title: "Private"})
				case "archive pending title":
					rows = append(rows, proto.SessionSummary{LogicalID: "live"})
				}
			}
			p := m.top()
			// Both the original request and the recheck race a change hint.
			// Hold each real response until its hint has reached the model.
			var last delayedHistory
			for attempt := range 2 {
				d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{
					Sessions: rows, Next: "next", Total: 40, TitlesPending: stage == "archive pending title",
				}, nil))
				require.That(t, cmd != nil && cmd() == nil, "missing page request", attempt)
				reply := <-m.conn.Events()
				wantPages(t, d, query)
				if attempt == 1 && query.Cursor != "" {
					d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
					drain(t, m, m.update(historyTick(t, m)))
					wantRefresh(t, d, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
					require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), sessionNames(m))
				}
				if attempt == 1 && len(rows) == 2 && rows[1].LogicalID == "live" {
					drain(t, m, m.acceptLive([]proto.SessionInfo{{LogicalID: "live", Session: "writer", Hidden: true}}))
					if stage == "writer exits" {
						drain(t, m, m.acceptLive(nil))
					}
				}
				last = historyTick(t, m)
				cmd = m.receive(reply)
			}
			require.That(t, cmd == nil && !p.resumeBusy, "still requesting the same page after two replies")
			require.That(t, p.nextPage == "next" && p.options[len(p.options)-1].label == "Visible", "valid result not published")
			mustNotContain(t, m, "Private")
			if query.Cursor != "" {
				require.That(t, len(p.options) == 21 && p.selected == 19, len(p.options), p.selected)
				require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), sessionNames(m))
			} else {
				require.That(t, len(p.options) == 1, len(p.options))
				// The outstanding debounce may refresh history, not start
				// another round of requests for this same picker page.
				drain(t, m, m.update(last))
				wantRefresh(t, d)
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestResumeTrailingChange(t *testing.T) {
	for _, mode := range []string{"title", "archive"} {
		for _, order := range []string{"debounce first", "page first"} {
			t.Run(mode+"/"+order, func(t *testing.T) {
				m, d := wideFixture(t)
				m.setLanguage("en")
				keep := proto.SessionSummary{LogicalID: "keep", Title: "Available", Cwd: m.opts.Cwd}
				old := proto.SessionsListResult{Sessions: []proto.SessionSummary{keep, {LogicalID: "gone", Title: "Private"}}, Total: 2}
				if mode == "title" {
					old = proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "keep"}}, Total: 1, TitlesPending: true}
				}
				query := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
				cmd := m.openResume(false)
				p := m.top()
				for attempt := range 2 {
					d.on(proto.MethodSessionsList, fixedReply(old, nil))
					require.That(t, cmd != nil && cmd() == nil, "missing picker call", attempt)
					page := <-m.conn.Events()
					wantPages(t, d, query)
					tick := historyTick(t, m)
					if attempt == 0 {
						cmd = m.receive(page)
						continue
					}
					// No further change arrives. Either the tick or the
					// superseded recheck can be the last message.
					answerActive(d, keep)
					if order == "debounce first" {
						drain(t, m, m.update(tick))
						drain(t, m, m.receive(page))
					} else {
						require.That(t, m.receive(page) == nil && !p.resumeBusy, "inline retry loop")
						drain(t, m, m.update(tick))
					}
				}
				if p.resumeBusy || len(p.options) != 1 || p.options[0].disabled || p.options[0].label != keep.Title {
					t.Errorf("lost last refresh: busy=%t rows=%v", p.resumeBusy, p.options)
				}
				wantRefresh(t, d, query)
				mustNotContain(t, m, "Private", "Loading…")
				press(t, m, key(tea.KeyEnter))
				require.That(t, nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen).LogicalID == "keep")
				wantSubscription(t, d, "keep")
			})
		}
	}
}

func TestResumeTrailingMembership(t *testing.T) {
	for _, mode := range []string{"archive in prefix", "new search match", "new session"} {
		t.Run(mode, func(t *testing.T) {
			m, d := wideFixture(t)
			query := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
			first := recentPage(0, "more")
			first.Total = 21
			d.on(proto.MethodSessionsList, fixedReply(first, nil))
			p := openProjectResume(t, m, d)
			keep := proto.SessionSummary{LogicalID: "keep", Title: "Result one"}
			old := proto.SessionsListResult{Sessions: []proto.SessionSummary{keep}, Total: 1}
			fresh := proto.SessionsListResult{Sessions: []proto.SessionSummary{keep, {LogicalID: "new", Title: "Result two"}}, Total: 2}
			var cmd tea.Cmd
			switch mode {
			case "archive in prefix":
				p.moveTo(m, 19)
				query.Cursor, old.Total = "more", 21
				cmd = m.resumeScrolled(p, 1)
				// The tail still exists, but a row on the first page was
				// archived after the last snapshot of this continuation.
				fresh.Sessions, fresh.Total = append(slices.Clone(first.Sessions[1:]), keep), 20
			case "new search match":
				p.edit.SetValue("Result")
				query.Query, old.TitlesPending = "Result", true
				cmd = m.update(debounced[resumeSearch](t, func() tea.Cmd { return m.popupChanged(p) }))
			default:
				cmd = m.refreshResume()
			}
			d.on(proto.MethodSessionsList, fixedReply(old, nil))
			var last delayedHistory
			for range 2 {
				require.That(t, cmd != nil && cmd() == nil)
				reply := <-m.conn.Events()
				wantPages(t, d, query)
				last = historyTick(t, m)
				cmd = m.receive(reply)
			}
			require.That(t, cmd == nil && !p.resumeBusy)
			d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
				q, _ := decode[proto.SessionsListParams](f.Params)
				if q.Cursor != "" {
					return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "list_changed"}
				}
				return fresh, nil
			})
			drain(t, m, m.update(last))
			if p.resumeBusy || len(p.options) != len(fresh.Sessions) {
				t.Errorf("did not settle final membership: busy=%t got %d rows, want %d", p.resumeBusy, len(p.options), len(fresh.Sessions))
			}
			requests := []proto.SessionsListParams{query}
			if query.Cursor != "" {
				requests = append(requests, proto.SessionsListParams{ProjectCwd: m.opts.Cwd})
			}
			waited := wantRefresh(t, d, requests...)
			if query.Cursor != "" {
				require.That(t, slices.Equal(waited, []string{"", "more", ""}), "list_changed did not restart at the head", waited)
				require.That(t, p.selected == 18 && p.options[p.selected].label == "listed-19" && p.nextPage == "", "restart displaced selection", p.selected)
			}
			for i, row := range fresh.Sessions {
				require.That(t, p.options[i].label == row.Title, i, p.options[i].label)
			}
			mustNotContain(t, m, "listed-0")
		})
	}
}

func TestResumeTrailingContinuation(t *testing.T) {
	m, d := wideFixture(t)
	first := recentPage(0, "more")
	d.on(proto.MethodSessionsList, fixedReply(first, nil))
	p := openProjectResume(t, m, d)
	p.moveTo(m, 19)
	query := proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "more"}
	cmd := m.resumeScrolled(p, 1)
	var tick delayedHistory
	for i := range 3 {
		d.on(proto.MethodSessionsList, fixedReply(titlePage("", true), nil))
		require.That(t, cmd != nil && cmd() == nil, "missing continuation", i)
		reply := <-m.conn.Events()
		wantPages(t, d, query)
		tick = historyTick(t, m)
		if i == 1 {
			// A failed sidebar read is not evidence for the picker.
			d.on(proto.MethodSessionsList, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
			drain(t, m, m.update(tick))
			wantRefresh(t, d)
		}
		cmd = m.receive(reply)
	}
	// Even a change during the trailing read cannot start an inline
	// retry cycle. Only the new change's debounce can drive another RPC.
	require.That(t, cmd == nil && !p.resumeBusy && len(p.options) == 20 && p.selected == 19, "lost place or retried inline")
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if q.ByLastUser {
			return first, nil
		}
		page := titlePage("Available", false)
		page.Next = "last"
		return page, nil
	})
	drain(t, m, m.update(tick))
	wantRefresh(t, d, query)
	require.That(t, !p.resumeBusy && len(p.options) == 22 && p.options[20].label == "Available" && p.selected == 19 && p.nextPage == "last")
}

func TestResumeLateArchive(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	owner := proto.SessionSummary{LogicalID: "owner", Title: "Private"}
	m.recent = []proto.SessionSummary{owner}
	child := proto.SessionInfo{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}
	drain(t, m, m.acceptLive([]proto.SessionInfo{child}))
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{
		Sessions: []proto.SessionSummary{owner, {LogicalID: "writer", Title: "Live"}, {LogicalID: "keep", Title: "Keep"}}, Next: "more",
	}, nil))
	cmd := m.openResume(false)
	var last delayedHistory
	for range 2 {
		require.That(t, cmd != nil && cmd() == nil)
		reply := <-m.conn.Events()
		wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd})
		last = historyTick(t, m)
		cmd = m.receive(reply)
	}
	p := m.top()
	require.That(t, cmd == nil && !p.resumeBusy && p.nextPage == "more", "dirty page did not settle")
	p.moveTo(m, 2)
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{
		Sessions: []proto.SessionSummary{{LogicalID: "tail", Title: "Tail"}}, Next: "last",
	}, nil))
	drain(t, m, m.resumeScrolled(p, 1))
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "more"})

	// The picker advanced before either source confirmed the archive.
	// Remove the old options without disturbing the chosen row or cursor.
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
	drain(t, m, m.update(last))
	wantRefresh(t, d, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	if len(p.options) != 3 || p.options[0].label != "Live" {
		t.Error("indexed archive left a selectable parent")
	}
	drain(t, m, m.acceptLive([]proto.SessionInfo{child, {LogicalID: "writer", Hidden: true}}))
	if len(p.options) != 2 || p.options[0].label != "Keep" || p.options[1].label != "Tail" || p.selected != 0 || p.resumePages[1].start != 1 || p.nextPage != "last" {
		t.Errorf("late archive left stale rows or displaced selection: %d options, selected %d", len(p.options), p.selected)
	}
	mustNotContain(t, m, "Private", "Live")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyEnter))
	require.That(t, nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen).LogicalID == "keep")
	wantSubscription(t, d, "keep")
}

func TestResumeIndexedRefreshPreservesPages(t *testing.T) {
	m, d := modelFixture(t)
	first := recentPage(0, "more")
	first.Total = 601
	handler := func(title string, pending bool) handler {
		return func(f proto.Frame) (any, *proto.Error) {
			q, _ := decode[proto.SessionsListParams](f.Params)
			if q.Cursor == "more" {
				return proto.SessionsListResult{Total: 601, Next: "last", TitlesPending: pending, Sessions: []proto.SessionSummary{{LogicalID: "target", Title: title}}}, nil
			}
			return first, nil
		}
	}
	d.on(proto.MethodSessionsList, handler("before", true))
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true})
	p := openProjectResume(t, m, d)
	// Moving down away from the end loads nothing.
	press(t, m, key(tea.KeyDown))
	noQueuedRequest(t, d)
	p.moveTo(m, 16)
	press(t, m, key(tea.KeyDown))
	more := proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "more"}
	wantPages(t, d, more)
	require.That(t, p.selected == 17, p.selected)
	p.moveTo(m, 20)
	mustContain(t, m, "before")
	mustNotContain(t, m, "21/601", "^L")
	d.on(proto.MethodSessionsList, handler("after", false))
	a, b := historyTick(t, m), historyTick(t, m)
	drain(t, m, m.update(a))
	noQueuedRequest(t, d)
	drain(t, m, m.update(b))
	wantRefresh(t, d, more)
	require.That(t, len(p.options) == 21 && p.selected == 20 && p.nextPage == "last", p.selected, p.nextPage)
	mustContain(t, m, "after")
}

// Scrolling while a page is in flight neither queues another page nor wraps
// past the last loaded row; the next scroll after the reply continues.
func TestResumeScrollLoadsOnePage(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsList, fixedReply(recentPage(0, "b"), nil))
	p := openProjectResume(t, m, d)
	require.That(t, len(p.options) == 20 && p.nextPage == "b", len(p.options), p.nextPage)
	p.moveTo(m, 19)
	cmd := m.resumeScrolled(p, 1)
	require.That(t, cmd != nil && p.resumeBusy, "no page requested")
	for range 3 {
		press(t, m, key(tea.KeyDown))
		require.That(t, m.resumeScrolled(p, 1) == nil, "queued a second page")
	}
	require.That(t, p.selected == 19, "wrapped past the end", p.selected)
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionsList, fixedReply(recentPage(20, "c"), nil))
	drain(t, m, cmd)
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "b"})
	require.That(t, len(p.options) == 40 && p.selected == 19 && p.nextPage == "c" && !p.resumeBusy, len(p.options), p.selected)
	require.That(t, m.resumeScrolled(p, 1) == nil, "loaded far from the end")
	require.That(t, m.resumeScrolled(p, -1) == nil && m.resumeScrolled(nil, 1) == nil, "upward or missing popup loaded")
}

func TestIndexedTitleLookupByID(t *testing.T) {
	m, d := modelFixture(t)
	m.cur.logicalID = "outside"
	drain(t, m, m.requestTabTitles())
	wantPages(t, d, proto.SessionsListParams{LogicalIDs: []string{"outside"}})
}
