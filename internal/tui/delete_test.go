package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func openDelete(t *testing.T, m *Model, d *fakeDaemon, tg target) proto.SessionsDeleteParams {
	t.Helper()
	drain(t, m, m.askDelete(tg))
	return nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDeletePreview)
}

func TestDeleteSingleDialog(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsDeletePreview, fixedReply(proto.SessionsDeletePreviewResult{
		SubagentCount: 2, SubagentWorktreeCount: 1, DeleteSubagents: "group",
	}, nil))
	tg := target{logicalID: "id", file: "/session", title: "Parent", worktree: "/tree"}
	preview := openDelete(t, m, d, tg)
	require.That(t, preview == (proto.SessionsDeleteParams{LogicalID: "id"}), preview)
	view := screen(m)
	checks := strings.Index(view, "[ ] 删除工作树")
	children := strings.Index(view, "同时删除 2 个子会话")
	actions := strings.Index(view, "› 取消")
	require.That(t, len(m.modals) == 1 && children >= 0 && children < checks && checks < actions, view)
	mustNotContain(t, m, "删除所有子会话", "保留子会话")
	require.That(t, strings.Contains(strings.Split(view[actions:], "\n")[0], "删除"), view)
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got.DeleteSubagents == "group" && got.RemoveWorktree == "" && m.top() == nil, got)
}

func TestDeletePreviewCancelledOrStale(t *testing.T) {
	m, d := modelFixture(t)
	tg := target{file: "/session"}
	cmd := m.askDelete(tg)
	press(t, m, key(tea.KeyEsc))
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionsDeletePreview, nil)
	require.That(t, m.top() == nil, "late reply reopened deletion")
	noQueuedRequest(t, d)

	d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{
		Code: proto.CodeConflict, Reason: "subagents_changed",
	}))
	openDelete(t, m, d, tg)
	press(t, m, key('y'))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{File: tg.file}) && m.top() == nil, got)
	require.That(t, strings.Contains(m.toast.text, "子会话已变化"), m.toast)
	wantRefresh(t, d)
}

func TestDeletePreviewFailureDoesNotSendDelete(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsDeletePreview, fixedReply(nil, &proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}))
	openDelete(t, m, d, target{file: "/session"})
	require.That(t, m.top() == nil && strings.Contains(m.toast.text, "无法预览删除选项"), m.toast)
	noQueuedRequest(t, d)
}

func TestDeletePreviewInvalidScope(t *testing.T) {
	m, d := modelFixture(t)
	for _, group := range []proto.SessionsDeletePreviewResult{
		{DeleteSubagents: "group"},
		{SubagentCount: 1},
		{DeleteSubagents: "group", SubagentCount: 1, SubagentWorktreeCount: 2},
		{DeleteBranches: "branches"},
		{WorktreeBranch: true},
		{DeleteBranches: "branches", SubagentBranchCount: 1},
	} {
		d.on(proto.MethodSessionsDeletePreview, fixedReply(group, nil))
		openDelete(t, m, d, target{file: "/session"})
		require.That(t, m.top() == nil && strings.Contains(m.toast.text, "无法核实删除范围"), group, m.toast)
		noQueuedRequest(t, d)
	}
}

func TestDeleteImmediate(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	x.snapshot.Meta.ProjectCwd = x.snapshot.Meta.Cwd
	m.recent = []proto.SessionSummary{{LogicalID: x.logicalID, File: x.file}, {LogicalID: "b", File: x.file}}
	openDelete(t, m, d, x.target())
	press(t, m, key(tea.KeyEsc))
	noQueuedRequest(t, d)

	openDelete(t, m, d, x.target())
	m.generation++
	press(t, m, key('y'))
	noQueuedRequest(t, d)
	require.That(t, m.top() == nil && len(sessionEntries(m)) == 2, "stale confirmation affected sidebar")

	openDelete(t, m, d, x.target())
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
	d.on(proto.MethodSessionsDeletePreview, fixedReply(proto.SessionsDeletePreviewResult{SubagentCount: 2, DeleteSubagents: "group"}, nil))
	// A conflict even after confirmation must refresh the list, not prompt twice.
	d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{
		Code: proto.CodeConflict, Reason: "subagents_changed",
	}))
	for _, confirm := range []bool{false, true} {
		got := openDelete(t, m, d, tg)
		want := proto.SessionsDeleteParams{ArchivedID: "a", DeleteAll: "threads"}
		require.That(t, got == want, got)
		mustContain(t, m, "Parent", "2 个子会话", "已归档", "子线程", "[ ] 删除工作树")
		noQueuedRequest(t, d)
		if !confirm {
			press(t, m, key(tea.KeyEnter))
			noQueuedRequest(t, d)
			continue
		}
		press(t, m, key(tea.KeyUp), key(' '))
		mustContain(t, m, "[x] 删除工作树", "同时删除 2 个子会话")
		press(t, m, key(' '))
		mustContain(t, m, "[ ] 删除工作树", "同时删除 2 个子会话")
		require.That(t, m.top().warning == "", "history deletion must not warn about checkout removal")
		press(t, m, key('y'))
		want.DeleteSubagents = "group"
		got = nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		require.That(t, got == want && m.top() == nil, got, "must not confirm twice")
		wantRefresh(t, d)
	}
}

func TestDeleteGroupClosesColdTabs(t *testing.T) {
	m, d := modelFixture(t)
	// No live handle to send session.closed after a reconnect.
	parent, child, draft := m.addTab("/repo"), m.addTab("/repo"), m.addTab("/repo")
	parent.logicalID, child.logicalID, draft.logicalID = "parent", "child", "draft"
	child.delegatedBy, draft.snapshot.Meta.DelegatedBy = "parent", "parent"
	draft.editor.SetValue("keep this input")
	fork, other := m.addTab("/repo"), m.addTab("/repo")
	fork.logicalID, other.logicalID, other.delegatedBy = "fork", "other", "elsewhere"
	d.on(proto.MethodSessionsDeletePreview, fixedReply(proto.SessionsDeletePreviewResult{SubagentCount: 2, DeleteSubagents: "group"}, nil))
	openDelete(t, m, d, target{logicalID: parent.logicalID, file: "/session"})
	mustContain(t, m, "同时删除 2 个子会话")
	press(t, m, key('y'))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got.DeleteSubagents == "group")
	require.That(t, m.byLogical("parent") == nil && m.byLogical("child") == nil && m.byLogical("draft") == nil, "stale group tab")
	require.That(t, m.byLogical("fork") == fork && m.byLogical("other") == other, "unrelated tab closed")
	require.That(t, m.byID(draft.id) == draft && !draft.isChild() && draft.editor.Value() == "keep this input", "draft not preserved")
}

func TestDeleteDelegatedSessionKeepsInheritedWorktree(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	meta := &x.snapshot.Meta
	meta.ProjectCwd, meta.Cwd, meta.DelegatedBy = "/project", "/tree", "parent"
	row := proto.SessionSummary{ProjectCwd: meta.ProjectCwd, Cwd: meta.Cwd, DelegatedBy: meta.DelegatedBy}
	require.That(t, summaryTarget(row, "", "").worktree == "", "history offers inherited worktree")
	openDelete(t, m, d, x.target())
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
	d.on(proto.MethodSessionsDeletePreview, fixedReply(proto.SessionsDeletePreviewResult{SubagentCount: 2, DeleteSubagents: "group"}, nil))
	openDelete(t, m, d, target{logicalID: "a", title: strings.Repeat("long title ", 12), file: "/session", worktree: "/tree"})
	press(t, m, key(tea.KeyUp), key(' '))
	mustContain(t, m, "Shift+↑↓")
	p := m.top()
	require.That(t, !p.messageEnd && len(p.options) == 3)
	press(t, m, key(tea.KeyRight), key(tea.KeyEnter), key('y'))
	g := m.lay.popup
	drain(t, m, m.popupClick(p, g, g.x+g.actionButtons[1].x, g.y+g.actionButtons[1].y))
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
		d.on(proto.MethodSessionsDeletePreview, fixedReply(proto.SessionsDeletePreviewResult{SubagentCount: 3, SubagentWorktreeCount: 2, DeleteSubagents: "group"}, nil))
		want := openDelete(t, m, d, target{logicalID: "a", file: "/session", worktree: parent})
		if parent != "" {
			press(t, m, key(tea.KeyUp), key(' '), key(tea.KeyLeft))
			want.RemoveWorktree = parent
		}
		mustContain(t, m, "› Cancel", "3 subagents", "2 subagent worktrees", "Uncommitted", "untracked files", "branches")
		require.That(t, m.top().warning != "", "missing subagent worktree warning")
		mustNotContain(t, m, "Keep subagent", "Delete all subagents")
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

func TestDeleteManagedBranches(t *testing.T) {
	for _, children := range []bool{false, true} {
		m, d := modelFixture(t)
		group := proto.SessionsDeletePreviewResult{WorktreeBranch: true, DeleteBranches: "branches"}
		if children {
			group.DeleteSubagents, group.SubagentCount, group.SubagentWorktreeCount, group.SubagentBranchCount = "group", 1, 1, 1
		}
		d.on(proto.MethodSessionsDeletePreview, fixedReply(group, nil))
		d.on(proto.MethodSessionsDelete, fixedReply(proto.SessionsDeleteResult{}, nil))
		x := focusLive(t, m, d, "id")
		x.snapshot.Meta.ProjectCwd, x.snapshot.Meta.Cwd = "/project", "/tree"
		openDelete(t, m, d, x.target())
		if children {
			mustContain(t, m, "1 个受管本地分支")
		} else {
			mustNotContain(t, m, "受管本地分支")
		}
		press(t, m, key(tea.KeyUp), key(' '))
		if children {
			mustContain(t, m, "2 个受管本地分支")
		} else {
			mustContain(t, m, "1 个受管本地分支")
		}
		mustNotContain(t, m, "保留 Git 分支")
		press(t, m, key(' '))
		screen(m)
		press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
		got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		require.That(t, got.RemoveWorktree == "" && (got.DeleteBranches == "branches") == children, got)
		require.That(t, strings.Contains(m.toast.text, "本地分支") == children, m.toast)
	}
}

func TestDeleteCheckboxStale(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsDeletePreview, fixedReply(proto.SessionsDeletePreviewResult{SubagentCount: 1, SubagentWorktreeCount: 1, DeleteSubagents: "group"}, nil))
	openDelete(t, m, d, target{file: "/session"})
	mustContain(t, m, "1 个子会话工作树", "未提交", "未跟踪", "保留 Git 分支")
	require.That(t, len(m.top().options) == 2, "expected only cancel and delete")
	mustNotContain(t, m, "保留子会话历史")
	m.generation++
	press(t, m, key('y'))
	require.That(t, m.top() == nil)
	noQueuedRequest(t, d)
}

func TestDeleteCheckboxSelection(t *testing.T) {
	for _, initial := range []string{"", "/tree"} {
		m, d := modelFixture(t)
		tg := target{logicalID: "a", file: "/session", worktree: "/tree", title: "Parent"}
		d.on(proto.MethodSessionsDeletePreview, fixedReply(proto.SessionsDeletePreviewResult{SubagentCount: 2, DeleteSubagents: "group"}, nil))
		want := openDelete(t, m, d, tg)
		if initial != "" {
			press(t, m, key(tea.KeyUp), key(' '), key(tea.KeyLeft))
		}
		mustContain(t, m, "Space", "同时删除 2 个子会话")
		g := m.lay.popup
		drain(t, m, m.popupClick(m.top(), g, g.x+2, g.y+g.optionY))
		want.DeleteSubagents = "group"
		if initial == "" {
			want.RemoveWorktree = tg.worktree
			mustContain(t, m, "[x] 删除工作树", "未跟踪文件")
		} else {
			want.RemoveWorktree = ""
			mustContain(t, m, "[ ] 删除工作树")
		}
		noQueuedRequest(t, d)
		g = m.lay.popup
		action := g.actionButtons[1]
		drain(t, m, m.popupClick(m.top(), g, g.x+action.x, g.y+action.y))
		got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
		require.That(t, got == want && m.top() == nil, got, want)
	}
}

func TestDeleteWorktree(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	const cwd = "/project/树 1\x1b[31m"
	x.snapshot.Meta.ProjectCwd, x.snapshot.Meta.Cwd = "/project", cwd
	openDelete(t, m, d, x.target())
	mustContain(t, m, "/project/树 1", "› 取消", "[ ] 删除工作树")
	require.That(t, m.top().warning == "", "unchecked worktree warning")
	require.That(t, !strings.Contains(m.top().options[0].detail, "\x1b"), "unsanitized worktree path")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil, "default should cancel")
	noQueuedRequest(t, d)
	openDelete(t, m, d, x.target())
	screen(m)
	press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{LogicalID: "a"}), got)

	d.on(proto.MethodSessionsDelete, fixedReply(proto.SessionsDeleteResult{WorktreeRemoved: true}, nil))
	openDelete(t, m, d, x.target())
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	mustContain(t, m, "[x] 删除工作树", "未提交", "未跟踪", "保留 Git 分支")
	press(t, m, key(tea.KeyRight))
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
	openDelete(t, m, d, x.target())
	press(t, m, key(tea.KeyUp), key(' '))
	mustContain(t, m, "[x] 删除工作树")
	press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{ArchivedID: "a", RemoveWorktree: "/tree"}), got)
}

func TestDeleteArchivedWorktree(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	row := proto.SessionSummary{LogicalID: "a", DeleteAll: "set", ProjectCwd: "/project", Cwd: "/project/other tree", Title: "archived"}
	d.on(proto.MethodSessionsList, archivedRow(row))
	drain(t, m, m.resumeScope(true, true))
	wantPages(t, d, proto.SessionsListParams{Hidden: true})
	p := m.top()
	press(t, m, key(tea.KeyDelete))
	expect(t, d, proto.MethodSessionsDeletePreview, nil)
	mustContain(t, m, row.Cwd, "subthreads", "[ ] Delete worktree")
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.top() == p, "cancel lost archived picker")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyDelete), key(tea.KeyUp), key(' '))
	expect(t, d, proto.MethodSessionsDeletePreview, nil)
	mustContain(t, m, "[x] Delete worktree", "Uncommitted", "untracked files", "branch")
	press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	want := proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: row.DeleteAll, RemoveWorktree: row.Cwd}
	require.That(t, got == want && m.top() == p && m.toast.level == levelWarning, got, m.toast)
	mustContain(t, m, "Session deleted, worktree not removed")
}
