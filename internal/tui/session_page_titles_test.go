package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func titlePage(title string, pending bool) proto.SessionsListResult {
	return proto.SessionsListResult{Total: 2, TitlesPending: pending, Sessions: []proto.SessionSummary{
		{LogicalID: "cold", File: "/private/cold.jsonl", FirstMessage: title, Modified: 2},
		{LogicalID: "other", Name: "Already named", Modified: 1},
	}}
}

func TestSidebarTitlesWaitForWholePage(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	serve := func(title string, pending bool) {
		d.on(proto.MethodSessionsList, fixedReply(titlePage(title, pending), nil))
	}
	serve("", true)
	drain(t, m, m.history())
	project := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
	wantPages(t, d, project)
	mustContain(t, m, "加载标题中")
	mustNotContain(t, m, "未命名会话", "Already named", "cold.jsonl")
	ctx, layout := sideLayout(m)
	require.That(t, len(m.sideEntries()) == 0 && len(ctx.History) == 1 && m.recent[0].LogicalID == "cold", ctx.History)
	move(m, 3, layout.HistoryStart)
	drain(t, m, m.sidebarClick(3, layout.HistoryStart))
	noQueuedRequest(t, d)

	// An open tab may use this same page for its own title. Don't replace
	// a known title or announce a missing name until lookup has completed.
	tab := &tab{logicalID: "cold"}
	require.That(t, m.tabName(tab) == "加载中…", m.tabName(tab))
	tab.listTitle = "Cached card"
	require.That(t, m.tabName(tab) == "Cached card", m.tabName(tab))
	serve("Ready title", false)
	drain(t, m, m.update(historyTick(t, m)))
	wantRefresh(t, m, d)
	mustContain(t, m, "Ready title", "Already named")
	require.That(t, m.tabName(tab) == "Ready title", m.tabName(tab))
	serve("", true)
	drain(t, m, m.history())
	mustContain(t, m, "Ready title")
	mustNotContain(t, m, "未命名会话", "加载标题中")
	serve("", false)
	drain(t, m, m.history())
	wantPages(t, d, project, project)
	mustContain(t, m, "未命名会话")
}

func TestParkedWorkspaceWaitsForPageTitles(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	s := &daemonScope{key: "parked", cwd: "/other"}
	m.workspace = s
	m.mergeRecent(s, "", proto.SessionsListResult{Next: "next", Sessions: []proto.SessionSummary{{LogicalID: "known", Name: "First page"}}})
	second := titlePage("", true)
	second.Next = "third"
	m.mergeRecent(s, "next", second)
	ctx, _ := sideLayout(m)
	require.That(t, len(ctx.History) == 1 && ctx.History[0] == "First page" && len(m.recent) == 0, ctx.History)
	m.mergeRecent(s, "next", titlePage("Second page", false))
	ctx, _ = sideLayout(m)
	require.That(t, len(ctx.History) == 3 && ctx.History[0] == "Second page" && len(m.recent) == 0, ctx.History)
}

func TestResumeTitlesWaitForWholePage(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	serve := func(title string, pending bool) {
		d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
			q, _ := decode[proto.SessionsListParams](f.Params)
			if q.ProjectCwd != "" { // Keep the separate sidebar out of the result.
				return proto.SessionsListResult{}, nil
			}
			return titlePage(title, pending), nil
		})
	}
	all := proto.SessionsListParams{}
	refresh := func(title string, pending bool) {
		t.Helper()
		serve(title, pending)
		drain(t, m, m.update(historyTick(t, m)))
		wantRefresh(t, m, d, all)
	}
	serve("", true)
	drain(t, m, m.openResume(true))
	wantPages(t, d, all)
	p := m.top()
	mustContain(t, m, "加载中")
	mustNotContain(t, m, "未命名会话", "没有历史会话", "Already named", "cold.jsonl")
	refresh("Ready title", false)
	mustContain(t, m, "Ready title", "Already named")
	p.moveTo(m, 1)
	refresh("", true)
	mustContain(t, m, "Ready title")
	mustNotContain(t, m, "未命名会话")
	require.That(t, p.selected == 1, p.selected)
	// Keep only the title on a refresh, not old actions or a stale version.
	updated := titlePage("", true)
	updated.Sessions[0].Session = "new-handle"
	drain(t, m, m.resumeReady(request{version: p.version}, updated))
	require.That(t, p.options[0].data.(proto.SessionSummary).Session == "new-handle", p.options)
	mustContain(t, m, "Ready title")
	updated = titlePage("", true)
	updated.Sessions[0].Modified++
	drain(t, m, m.resumeReady(request{version: p.version}, updated))
	mustNotContain(t, m, "Ready title", "未命名会话")
	refresh("", false)
	mustContain(t, m, "未命名会话")
	serve("", true)
	resumeInput(t, m, tea.PasteMsg{Content: "cold"})
	wantPages(t, d, proto.SessionsListParams{Query: "cold"})
	mustContain(t, m, "搜索中")
	mustNotContain(t, m, "未命名会话", "Already named", "无匹配项")
}

func TestResumeWaitsForAppendedTitles(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	serve := func(pending bool) {
		d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
			q, _ := decode[proto.SessionsListParams](f.Params)
			if q.Cursor == "" {
				return recentPage(0, "next"), nil
			}
			if q.Cursor != "next" {
				return nil, &proto.Error{Code: proto.CodeBadRequest}
			}
			page := titlePage("", pending)
			page.Next, page.Total = "third", 60
			if !pending {
				page.Sessions[0].Name = "Now ready"
			}
			return page, nil
		})
	}
	serve(true)
	drain(t, m, m.openResume(true))
	wantPages(t, d, proto.SessionsListParams{})
	p := m.top()
	p.moveTo(m, 19)
	screen(m)
	top := p.top
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	next := proto.SessionsListParams{Cursor: "next"}
	wantPages(t, d, next)
	require.That(t, len(p.options) == 20 && p.selected == 19 && p.top == top, len(p.options), p.selected, p.top)
	serve(false)
	drain(t, m, m.update(historyTick(t, m)))
	wantRefresh(t, m, d, next)
	require.That(t, len(p.options) == 22 && p.selected == 19 && p.options[20].label == "Now ready" && p.nextPage == "third", p.options, p.selected, p.nextPage)
}
