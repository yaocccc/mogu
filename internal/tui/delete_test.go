package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestDeleteImmediate(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	x.snapshot.Meta.ProjectCwd = x.snapshot.Meta.Cwd
	m.recent = []proto.SessionSummary{{LogicalID: x.logicalID, File: x.file}, {LogicalID: "b", File: x.file}}
	m.askDelete(x.target())
	press(t, m, key(tea.KeyEsc))
	noQueuedRequest(t, d)

	m.askDelete(x.target())
	m.generation++
	press(t, m, key('y'))
	noQueuedRequest(t, d)
	require.That(t, m.top() == nil && len(sessionEntries(m)) == 2, "stale confirmation affected sidebar")

	m.askDelete(x.target())
	cmd := m.update(key('y'))
	if p := m.top(); p != nil {
		t.Fatalf("confirmation left a popup instead of deleting immediately: %s", p.title)
	}
	require.That(t, cmd != nil && cmd() == nil, "confirmation must send directly without another update")
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{File: x.file}), got)
	noQueuedRequest(t, d)
}

func TestDeleteSubagentsConfirmation(t *testing.T) {
	m, d := modelFixture(t)
	tg := target{logicalID: "a", title: "Parent", deleteAll: "threads", archived: true, worktree: "/tree"}
	d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{
		Code: proto.CodeConflict, Reason: "confirm_subagents", SubagentCount: 2, DeleteSubagents: "group",
	}))
	for _, confirm := range []bool{false, true} {
		drain(t, m, m.remove(tg, "/tree"))
		got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		want := proto.SessionsDeleteParams{ArchivedID: "a", DeleteAll: "threads", RemoveWorktree: "/tree"}
		require.That(t, got == want, got)
		mustContain(t, m, "Parent", "2 个子会话", "已归档", "子线程", "[x] 删除工作树")
		noQueuedRequest(t, d)
		if !confirm {
			press(t, m, key(tea.KeyEnter))
			noQueuedRequest(t, d)
			continue
		}
		press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(' '))
		mustContain(t, m, "[x] 删除所有子会话", "[ ] 删除工作树")
		require.That(t, m.top().warning == "", "history deletion must not warn about checkout removal")
		press(t, m, key('y'))
		want.RemoveWorktree = ""
		want.DeleteSubagents = "group"
		got = nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		require.That(t, got == want && m.top() == nil, got, "must not confirm twice")
		wantRefresh(t, d)
	}
}

func TestDeleteDelegatedSessionKeepsInheritedWorktree(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	meta := &x.snapshot.Meta
	meta.ProjectCwd, meta.Cwd, meta.DelegatedBy = "/project", "/tree", "parent"
	row := proto.SessionSummary{ProjectCwd: meta.ProjectCwd, Cwd: meta.Cwd, DelegatedBy: meta.DelegatedBy}
	require.That(t, summaryTarget(row, "", "").worktree == "", "history offers inherited worktree")
	m.askDelete(x.target())
	require.That(t, !strings.Contains(screen(m), "删除工作树"), "live session offers inherited worktree")
	press(t, m, key('y'))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{File: x.file}), got)

	row.DelegatedBy, row.ParentLogicalID = "", "parent"
	require.That(t, summaryTarget(row, "", "").worktree == row.Cwd, "normal fork lost worktree option")
}

func TestDeleteParentWorktreeRequiresVisibleWarning(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	m.update(tea.WindowSizeMsg{Width: 48, Height: 15})
	d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{
		Code: proto.CodeConflict, Reason: "confirm_subagents", SubagentCount: 2, DeleteSubagents: "group",
	}))
	drain(t, m, m.remove(target{logicalID: "a", title: strings.Repeat("long title ", 12), file: "/session", worktree: "/tree"}, "/tree"))
	nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	mustContain(t, m, "Shift+↑↓")
	p := m.top()
	require.That(t, !p.messageEnd && len(p.options) == 4)
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter), key('y'))
	g := m.lay.popup
	drain(t, m, m.popupClick(p, g, g.x+2, g.y+g.optionY))
	noQueuedRequest(t, d)
	require.That(t, m.top() == p)
	for i := 0; !p.messageEnd && i < 40; i++ {
		press(t, m, tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift})
		screen(m)
	}
	require.That(t, p.messageEnd, screen(m))
	press(t, m, key('y'))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got.RemoveWorktree == "/tree" && got.DeleteSubagents == "group", got)
}

func TestDeleteSubagentWorktrees(t *testing.T) {
	for _, parent := range []string{"", "/tree"} {
		m, d := modelFixture(t)
		m.setLanguage(i18n.English)
		d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{
			Code: proto.CodeConflict, Reason: "confirm_subagents", SubagentCount: 3, SubagentWorktreeCount: 2, DeleteSubagents: "group",
		}))
		drain(t, m, m.remove(target{logicalID: "a", file: "/session", worktree: parent}, parent))
		want := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		mustContain(t, m, "› Cancel", "3 subagents", "2 subagent worktrees", "Uncommitted", "untracked files", "branches")
		p := m.top()
		press(t, m, key(tea.KeyDown), key(' '))
		mustNotContain(t, m, "2 subagent worktrees")
		require.That(t, (p.warning != "") == (parent != ""), p.warning)
		press(t, m, key(' '))
		m.update(tea.WindowSizeMsg{Width: 40, Height: 6})
		screen(m)
		press(t, m, key('y'))
		noQueuedRequest(t, d)
		m.update(tea.WindowSizeMsg{Width: 120, Height: 40})
		mustContain(t, m, "2 subagent worktrees")
		d.on(proto.MethodSessionsDelete, fixedReply(proto.SessionsDeleteResult{SubagentWorktreesIncomplete: true}, nil))
		press(t, m, key('y'))
		want.DeleteSubagents = "group"
		got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		require.That(t, got == want && m.toast.level == levelWarning, got, m.toast)
		require.That(t, strings.Contains(m.toast.text, "subagent worktrees") && strings.Contains(m.toast.text, "parent worktree") == (parent != ""), m.toast)
	}
}

func TestDeleteCheckboxStale(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{
		Code: proto.CodeConflict, Reason: "confirm_subagents", SubagentCount: 1, SubagentWorktreeCount: 1, DeleteSubagents: "group",
	}))
	drain(t, m, m.remove(target{file: "/session"}, ""))
	mustContain(t, m, "1 个子会话工作树", "未提交", "未跟踪", "保留 Git 分支")
	nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "[ ] 删除所有子会话", "保留子会话历史")
	m.generation++
	press(t, m, key('y'))
	require.That(t, m.top() == nil)
	noQueuedRequest(t, d)
}

func TestDeleteCheckboxRetry(t *testing.T) {
	for _, initial := range []string{"", "/tree"} {
		m, d := modelFixture(t)
		tg := target{logicalID: "a", file: "/session", worktree: "/tree", title: "Parent"}
		d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{
			Code: proto.CodeConflict, Reason: "confirm_subagents", SubagentCount: 2, DeleteSubagents: "group",
		}))
		drain(t, m, m.remove(tg, initial))
		want := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		mustContain(t, m, "[x] 删除所有子会话", "Space", "2 个子会话")
		press(t, m, key(tea.KeyDown), key(' '))
		mustContain(t, m, "[ ] 删除所有子会话", "保留子会话历史")
		g := m.lay.popup
		drain(t, m, m.popupClick(m.top(), g, g.x+2, g.y+g.optionY+3))
		want.KeepSubagents = "group"
		if initial == "" {
			want.RemoveWorktree = tg.worktree
			mustContain(t, m, "[x] 删除工作树", "未跟踪文件")
		} else {
			want.RemoveWorktree = ""
			mustContain(t, m, "[ ] 删除工作树")
		}
		noQueuedRequest(t, d)
		press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
		got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		require.That(t, got == want && m.top() == nil, got, want)
	}
}

func TestDeleteWorktree(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	const cwd = "/project/树 1\x1b[31m"
	x.snapshot.Meta.ProjectCwd, x.snapshot.Meta.Cwd = "/project", cwd
	m.askDelete(x.target())
	mustContain(t, m, "/project/树 1", "› 取消", "[ ] 删除工作树")
	require.That(t, m.top().warning == "", "unchecked worktree warning")
	require.That(t, !strings.Contains(m.top().message, "\x1b"), "unsanitized confirmation")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil, "default should cancel")
	noQueuedRequest(t, d)
	m.askDelete(x.target())
	screen(m)
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{File: "/sessions/a.jsonl"}), got)

	d.on(proto.MethodSessionsDelete, fixedReply(proto.SessionsDeleteResult{WorktreeRemoved: true}, nil))
	m.askDelete(x.target())
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "[x] 删除工作树", "未提交", "未跟踪", "保留 Git 分支")
	press(t, m, key(tea.KeyDown))
	cmd := m.update(key(tea.KeyEnter))
	x.snapshot.Meta.Cwd = "/changed"
	drain(t, m, cmd)
	got = nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	want := proto.SessionsDeleteParams{LogicalID: "a", RemoveWorktree: cwd}
	require.That(t, got == want && m.toast.level == levelInfo, got, m.toast)
	noQueuedRequest(t, d)
}

func TestDeleteArchivedOpenTab(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	x.snapshot.Meta.ProjectCwd, x.snapshot.Meta.Cwd = "/project", "/tree"
	// Another client archived the session while this tab stayed open.
	m.openedLive = true
	drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: x.session, LogicalID: x.logicalID, Hidden: true}}))
	m.askDelete(x.target())
	press(t, m, key(tea.KeyDown), key(' '))
	mustContain(t, m, "[x] 删除工作树")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{ArchivedID: "a", RemoveWorktree: "/tree"}), got)
}

func TestDeleteArchivedWorktree(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	row := proto.SessionSummary{LogicalID: "a", DeleteAll: "set", ProjectCwd: "/project", Cwd: "/project/other tree", Name: "archived"}
	d.on(proto.MethodSessionsList, archivedRow(row))
	drain(t, m, m.resumeScope(true, true))
	wantPages(t, d, proto.SessionsListParams{Hidden: true})
	p := m.top()
	press(t, m, key(tea.KeyDelete))
	mustContain(t, m, row.Cwd, "subthreads", "[ ] Delete worktree")
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.top() == p, "cancel lost archived picker")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyDelete), key(tea.KeyDown), key(' '))
	mustContain(t, m, "[x] Delete worktree", "Uncommitted", "untracked files", "branch")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	want := proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: row.DeleteAll, RemoveWorktree: row.Cwd}
	require.That(t, got == want && m.top() == p && m.toast.level == levelWarning, got, m.toast)
	mustContain(t, m, "Session deleted, worktree not removed")
}
