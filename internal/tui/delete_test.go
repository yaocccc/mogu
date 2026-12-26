package tui

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// Run only the undo timer on virtual time, not the fixture's socket calls.
func deleteTimer(t *testing.T, m *Model, confirm tea.KeyPressMsg) (msg tea.Msg) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		cmd := m.update(confirm)
		require.That(t, cmd != nil && m.top() != nil && m.top().tag == "undoDelete", "missing undo window")
		msg = cmd()
		require.That(t, time.Since(start) == 3*time.Second, "wrong undo delay", time.Since(start))
	})
	return msg
}

func TestDeleteUndo(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	x.snapshot.Meta.ProjectCwd = x.snapshot.Meta.Cwd
	m.recent = []proto.SessionSummary{{LogicalID: x.logicalID, File: x.file}, {LogicalID: "b", File: x.file}}
	m.askDelete(x.target())
	old := deleteTimer(t, m, key('y'))
	mustContain(t, m, "撤销")
	s := m.sidebarSessions()
	require.That(t, !slices.Contains(sessionTabs(m), x) && len(s) == 1 && s[0].entry.sum.LogicalID == "b", "pending delete visible")
	press(t, m, key(tea.KeyEsc))
	s = m.sidebarSessions()
	require.That(t, slices.Contains(sessionTabs(m), x) && len(s) == 2, "undo did not restore sidebar")
	m.askDelete(x.target())
	next := deleteTimer(t, m, key('y'))
	drain(t, m, m.update(old))
	noQueuedRequest(t, d)
	m.generation++
	drain(t, m, m.update(next))
	noQueuedRequest(t, d)
	require.That(t, m.top() == nil && len(sessionEntries(m)) == 2, "stale deletion remained pending")
}

func TestDeleteWorktree(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	const cwd = "/project/树 1\x1b[31m"
	x.snapshot.Meta.ProjectCwd, x.snapshot.Meta.Cwd = "/project", cwd
	m.askDelete(x.target())
	mustContain(t, m, "/project/树 1", "取消", "仅删除会话", "连同工作树删除", "未提交", "未跟踪", "保留分支")
	require.That(t, !strings.Contains(m.top().message, "\x1b"), "unsanitized confirmation")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil, "default should cancel")
	noQueuedRequest(t, d)
	m.askDelete(x.target())
	press(t, m, key(tea.KeyDown))
	msg := deleteTimer(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	drain(t, m, m.update(msg))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{File: "/sessions/a.jsonl"}), got)

	d.on(proto.MethodSessionsDelete, fixedReply(proto.SessionsDeleteResult{WorktreeRemoved: true}, nil))
	m.askDelete(x.target())
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	msg = deleteTimer(t, m, key(tea.KeyEnter))
	x.snapshot.Meta.Cwd = "/changed"
	drain(t, m, m.update(msg))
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
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	drain(t, m, m.update(deleteTimer(t, m, key(tea.KeyEnter))))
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
	mustContain(t, m, row.Cwd, "subthreads", "uncommitted", "branch", "Delete session only")
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	msg := deleteTimer(t, m, key(tea.KeyEnter))
	press(t, m, key(tea.KeyEnter))
	drain(t, m, m.update(msg))
	require.That(t, m.top() == p, "undo lost archived picker")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyDelete), key(tea.KeyDown), key(tea.KeyDown))
	msg = deleteTimer(t, m, key(tea.KeyEnter))
	drain(t, m, m.update(msg))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	want := proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: row.DeleteAll, RemoveWorktree: row.Cwd}
	require.That(t, got == want && m.top() == p && m.toast.level == levelWarning, got, m.toast)
	mustContain(t, m, "Session deleted, worktree not removed")
}
