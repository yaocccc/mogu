package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

const (
	wtManaged = "/home/u/.config/mogu/worktrees/project-12345678"
	wtAuth    = wtManaged + "/feat-auth"
)

func sampleWorktreesResult() proto.FSGitWorktreesResult {
	return proto.FSGitWorktreesResult{
		IsGit:       true,
		DefaultBase: "refs/heads/main",
		CanCreate:   true,
		Worktrees: []proto.GitWorktree{
			{Path: "/project", Cwd: "/project", Branch: "main", Head: "1111111", Current: true},
			{Path: wtAuth, Cwd: wtAuth, Branch: "feat/auth", Head: "2222222"},
			{Path: "/tmp/stale-wt", Branch: "stale", Unavailable: "missing"},
		},
		Refs: []proto.GitRef{
			{Ref: "refs/heads/main", Name: "main", Kind: "local", Current: true, CheckedOutAt: "/project"},
			{Ref: "refs/heads/feat/auth", Name: "feat/auth", Kind: "local", CheckedOutAt: wtAuth},
			{Ref: "refs/heads/old-local", Name: "old-local", Kind: "local"},
			{Ref: "refs/remotes/origin/main", Name: "origin/main", Kind: "remote"},
		},
	}
}

func worktreeFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	seedDraft(m)
	d.on(proto.MethodModelsPreview, func(proto.Frame) (any, *proto.Error) {
		return proto.ModelsPreviewResult{DefaultRoute: "fixture", Routes: []proto.ModelRoute{fixtureRoute()}}, nil
	})
	d.on(proto.MethodFSGitWorktrees, func(proto.Frame) (any, *proto.Error) { return sampleWorktreesResult(), nil })
	return m, d
}

func openWorktrees(t *testing.T, m *Model, d *fakeDaemon) *popup {
	t.Helper()
	drain(t, m, m.openWorktreePicker())
	var p proto.FSGitWorktreesParams
	expect(t, d, proto.MethodFSGitWorktrees, &p)
	require.That(t, p.Cwd == "/project", p)
	require.That(t, m.top() != nil && m.top().tag == worktreeTag && len(m.top().options) == 4, m.top())
	return m.top()
}

func TestDraftWorktreePickerSelectsExisting(t *testing.T) {
	m, d := worktreeFixture(t)
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		return proto.FSGitResult{Git: &view.GitStatus{Branch: "main"}}, nil
	})
	press(t, m, key('n', tea.ModCtrl))
	checkGeometry(t, m, 110, 34)
	require.That(t, m.lay.draftWorktree.w == 0, "no worktree row before the Git status")
	drain(t, m, m.requestGit())
	expect(t, d, proto.MethodFSGit, nil)
	checkGeometry(t, m, 110, 34)
	require.That(t, m.lay.draftWorktree.w > 0)
	wx, wy := m.lay.mainX+m.lay.draftWorktree.x+2, m.lay.draftWorktree.y
	require.That(t, m.pointerShapeAt(wx, wy) == pointerHand)

	// The popup loads its own list; a reply for another popup is ignored.
	m.cur.images = []view.Image{{Data: "aGVsbG8=", MimeType: "image/png"}}
	clickAt(t, m, wx, wy)
	expect(t, d, proto.MethodFSGitWorktrees, nil)
	p := m.top()
	require.That(t, p != nil && p.tag == worktreeTag && p.selected == 0 && p.options[0].current, p)
	m.worktreesReady(request{version: p.version + 1, tab: m.cur.id, cwd: "/project"}, proto.FSGitWorktreesResult{IsGit: true})
	require.That(t, len(p.options) == 4)
	mustContain(t, m, "Choose worktree", "Current directory · main", "feat/auth", "stale [missing]", "+ New worktree (created on send)")

	// A missing worktree cannot be chosen.
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.top() == p && m.cur.worktree == nil, "a disabled row was chosen")
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	var preview proto.ModelsPreviewParams
	expect(t, d, proto.MethodModelsPreview, &preview)
	require.That(t, m.top() == nil && preview.Cwd == wtAuth, preview)
	require.That(t, m.cur.cwd == wtAuth && m.cur.draftProjectCwd() == "/project" && m.cur.worktree.branch == "feat/auth" && len(m.cur.images) == 1)
	mustContain(t, m, "project ⌄", "Worktree · feat/auth")
	typeText(t, m, "keep my draft")
	require.That(t, strings.Contains(ansi.Strip(m.branchLabel(m.cur, 40)), "feat/auth"))

	// /worktree preselects the chosen worktree; Current directory switches back.
	m.cur.setDraft("")
	typeText(t, m, "/worktree")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodFSGitWorktrees, nil)
	require.That(t, m.top() != nil && m.top().selected == 1, m.top())
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, &preview)
	require.That(t, preview.Cwd == "/project" && m.cur.cwd == "/project" && m.cur.worktree == nil)

	m.cur.session = "s1"
	typeText(t, m, "/worktree")
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, m.top() == nil && strings.Contains(m.toast.text, "before sending"))
}

func TestDraftWorktreeDeferredCreateAndFailureRecovery(t *testing.T) {
	m, d := worktreeFixture(t)

	// One branch field: an existing free branch is checked out without a base.
	openWorktrees(t, m, d)
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.top() != nil && m.top().tag == worktreeTag+"-branch")
	typeText(t, m, "main")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() != nil && strings.Contains(m.top().message, "already checked out"), m.top())
	m.top().edit.SetValue("bad..branch")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() != nil && strings.Contains(m.top().message, "Invalid Git branch name"), m.top())
	m.top().edit.SetValue("old-local")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil && *m.cur.worktree == draftWorktree{mode: "create", branch: "old-local"}, m.cur.worktree)

	// A new name continues to the base list, preselecting the current branch.
	openWorktrees(t, m, d)
	require.That(t, m.top().selected == 3)
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top().edit.Value() == "old-local")
	m.top().edit.SetValue("feat/tui-wt")
	press(t, m, key(tea.KeyEnter))
	base := m.top()
	require.That(t, base != nil && base.tag == worktreeTag+"-base", base)
	o, _ := base.chosen()
	require.That(t, o.value == "refs/heads/main", o)
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, *m.cur.worktree == draftWorktree{mode: "create", branch: "feat/tui-wt", base: "refs/heads/main"}, m.cur.worktree)
	require.That(t, m.cur.cwd == "/project", "the directory changes only when the worktree exists")
	mustContain(t, m, "New · feat/tui-wt ← main (on send)")
	require.That(t, strings.Contains(ansi.Strip(m.branchLabel(m.cur, 40)), "+feat/tui-wt"))

	const created = wtManaged + "/feat-tui-wt"
	adds, news := 0, 0
	d.on(proto.MethodFSGitWorktreeAdd, func(f proto.Frame) (any, *proto.Error) {
		adds++
		var p proto.FSGitWorktreeAddParams
		require.NoError(t, json.Unmarshal(f.Params, &p))
		require.That(t, p == proto.FSGitWorktreeAddParams{Cwd: "/project", Branch: "feat/tui-wt", Base: "refs/heads/main"}, p)
		if adds == 1 {
			return nil, &proto.Error{Code: proto.CodeConflict, Reason: "missing_subdir", Message: "no subdir"}
		}
		return proto.FSGitWorktreeAddResult{Worktree: proto.GitWorktree{Path: created, Cwd: created, Branch: "feat/tui-wt"}, Cwd: created}, nil
	})
	var sent proto.SessionNewParams
	d.on(proto.MethodSessionNew, func(f proto.Frame) (any, *proto.Error) {
		news++
		require.NoError(t, json.Unmarshal(f.Params, &sent))
		if news == 1 {
			return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "route_unavailable", Message: "route offline"}
		}
		return proto.SessionOpened{Session: proto.SessionInfo{Session: "s-wt", LogicalID: "L-wt", SelectedRoute: sent.RouteID, SelectedThinking: sent.Thinking,
			SelectionVersion: 1, Cwd: created, ProjectCwd: "/project", Phase: proto.PhaseCold, Modified: time.Now().UnixMilli()}}, nil
	})

	// Creating the worktree fails: the draft and images return, nothing else is called.
	m.cur.images = []view.Image{{Data: "aGVsbG8=", MimeType: "image/png"}}
	typeText(t, m, "hello [image1]")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodFSGitWorktreeAdd, nil)
	noQueuedRequest(t, d)
	require.That(t, adds == 1 && news == 0 && !m.cur.creating && !m.cur.creatingWorktree && !m.cur.sending)
	require.That(t, m.cur.editor.Value() == "hello [image1]" && len(m.cur.images) == 1 && m.cur.worktree.mode == "create")
	require.That(t, strings.Contains(m.toast.text, "subdirectory"))

	// Created, then session.new is refused: the draft now targets the new worktree.
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodFSGitWorktreeAdd, nil)
	expect(t, d, proto.MethodSessionNew, nil)
	noQueuedRequest(t, d)
	require.That(t, sent.Cwd == created && sent.Project == "/project", sent)
	require.That(t, m.cur.cwd == created && *m.cur.worktree == draftWorktree{mode: "existing", path: created, branch: "feat/tui-wt"}, m.cur.worktree)
	require.That(t, m.cur.editor.Value() == "hello [image1]" && len(m.cur.images) == 1)

	// The retry never creates another worktree.
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionNew, nil)
	require.That(t, sent.Cwd == created && sent.Project == "/project" && adds == 2 && news == 2, sent)
	sub := firstSubscribedSubmit(t, d)
	require.That(t, sub.Session == "s-wt" && sub.Text == "hello [image1]" && len(sub.Images) == 1)
	require.That(t, m.cur.session == "s-wt" && m.cur.worktree == nil && !m.cur.creatingWorktree)
}

func TestDraftWorktreeMismatchRestoresDraft(t *testing.T) {
	m, d := worktreeFixture(t)
	press(t, m, key('n', tea.ModCtrl))
	drain(t, m, m.setDraftWorktree(m.cur, &draftWorktree{mode: "existing", path: wtAuth, branch: "feat/auth"}))
	expect(t, d, proto.MethodModelsPreview, nil)
	var sent proto.SessionNewParams
	d.on(proto.MethodSessionNew, func(f proto.Frame) (any, *proto.Error) {
		require.NoError(t, json.Unmarshal(f.Params, &sent))
		return nil, &proto.Error{Code: proto.CodeConflict, Reason: "worktree_mismatch", Message: "no longer valid"}
	})
	m.cur.images = []view.Image{{Data: "aGVsbG8=", MimeType: "image/png"}}
	typeText(t, m, "check [image1]")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionNew, nil)
	noQueuedRequest(t, d)
	require.That(t, sent.Cwd == wtAuth && sent.Project == "/project", sent)
	require.That(t, m.cur.creationID == "" && !m.cur.creating && !m.cur.sending)
	require.That(t, m.cur.editor.Value() == "check [image1]" && len(m.cur.images) == 1)
	require.That(t, strings.Contains(m.toast.text, "/worktree"), m.toast.text)
}

func TestSidebarAndResumeUseDaemonWorktreeLabels(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	const gone = wtManaged + "/old-gone"
	now := time.Now().UnixMilli()
	listRes := proto.SessionsListResult{Sessions: []proto.SessionSummary{
		{LogicalID: "L-main", File: "/s/main.jsonl", Name: "Main chat", Cwd: "/project", Modified: now - 1000},
		{LogicalID: "L-wt", File: "/s/wt.jsonl", Name: "Auth work", Cwd: wtAuth, ProjectCwd: "/project", Worktree: &proto.SessionWorktree{Label: "feat-auth"}, Modified: now - 2000},
		{LogicalID: "L-gone", File: "/s/gone.jsonl", Name: "Old work", Cwd: gone, ProjectCwd: "/project", Worktree: &proto.SessionWorktree{Label: "old-gone", Removed: true}, Modified: now - 3000},
	}}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) { return listRes, nil })
	drain(t, m, m.loadRecent(nil, ""))
	wantPages(t, d, proto.SessionsListParams{Cwd: "/project"})

	// Unsaved live sessions of the project join, wherever they run.
	m.running = []proto.SessionInfo{
		{Session: "live-wt", Title: "Unsaved wt", Cwd: wtAuth, ProjectCwd: "/project", Worktree: &proto.SessionWorktree{Label: "feat-auth"}, Modified: now},
		{Session: "live-other", Title: "Other repo", Cwd: "/elsewhere", Modified: now},
	}
	entries := m.sideEntries()
	require.Thatf(t, len(entries) == 4, "got %d entries", len(entries))
	ctx, _, _ := m.sidebarLayout(34)
	tags := []string{}
	for _, meta := range ctx.HistoryMeta {
		tags = append(tags, meta.Tag)
	}
	require.That(t, strings.Join(tags, ",") == "feat-auth,,feat-auth,old-gone" && ctx.HistoryMeta[3].TagRemoved, tags)
	mustContain(t, m, "[feat-auth]", "[old-gone]")

	checkGeometry(t, m, 120, 36)
	_, _, layout := m.sidebarLayout(36)
	m.trackPointer(2, layout.HistoryStart+3)
	box, ok := m.sidebarTooltipBox()
	var text strings.Builder
	for _, r := range box.rows {
		text.WriteString(strings.TrimSpace(strings.Trim(ansi.Strip(r), "╭╮╰╯─│")))
	}
	require.Thatf(t, ok && strings.Contains(text.String(), "Worktree: old-gone (removed)"), "tooltip %q", text.String())
	m.side.tooltip, m.side.pointerKnown = nil, false

	p := openProjectResume(t, m, d)
	require.That(t, len(p.options) == 3 && p.options[0].detail == "" && p.options[1].detail == "[feat-auth]" && p.options[2].detail == "[old-gone] (removed)", p.options)
	press(t, m, key(tea.KeyEscape))

	m.askDelete(summaryTarget(listRes.Sessions[1], "", "Auth work"))
	require.That(t, m.top() != nil && strings.Contains(m.top().message, "Git worktree directory and files are kept"))
	press(t, m, key(tea.KeyEscape))
	m.askDelete(summaryTarget(listRes.Sessions[0], "", "Main chat"))
	require.That(t, m.top() != nil && !strings.Contains(m.top().message, "Git worktree"))
}

func TestWorktreeDraftPreservedAcrossProjectSwitch(t *testing.T) {
	m, d := worktreeFixture(t)
	press(t, m, key('n', tea.ModCtrl))
	drain(t, m, m.setDraftCwd("/other"))
	require.That(t, m.cur.cwd == "/other" && m.cur.draftProjectCwd() == "/other" && m.cur.worktree == nil)

	drain(t, m, m.setDraftCwd("/project"))
	orig := m.cur
	drain(t, m, m.setDraftWorktree(orig, &draftWorktree{mode: "existing", path: wtAuth, branch: "feat/auth"}))
	expect(t, d, proto.MethodModelsPreview, nil)
	orig.editor.SetValue("in progress")
	drain(t, m, m.setDraftCwd("/other"))
	require.That(t, m.cur != orig && m.cur.cwd == "/other" && m.cur.worktree == nil)
	drain(t, m, m.setDraftCwd("/project"))
	require.That(t, m.cur == orig && orig.cwd == wtAuth && orig.draftProjectCwd() == "/project" && orig.worktree.branch == "feat/auth" && orig.editor.Value() == "in progress")
}
