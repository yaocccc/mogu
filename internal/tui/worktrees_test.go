package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func treeFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	m, d := modelFixture(t)
	m.setLanguage("en")
	seedDraft(m)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{{RouteID: "m1", BackendID: "pi", Model: "m1", Available: true, Images: true}}}, nil))
	d.on(proto.MethodWorktreesList, func(proto.Frame) (any, *proto.Error) {
		return proto.WorktreesListResult{DefaultDir: "/trees", Worktrees: []proto.Worktree{
			{Cwd: "/canonical", Branch: "main"}, {Cwd: "/trees/one", Branch: "one"},
		}}, nil
	})
	return m, d
}

func openTrees(t *testing.T, m *Model, d *fakeDaemon) {
	t.Helper()
	m.cur.setDraft("/worktree")
	drain(t, m, m.send())
	require.That(t, m.top() != nil && len(m.top().options) == 3, "missing worktree picker")
	var q proto.WorktreesListParams
	f := req(t, d)
	require.NoError(t, json.Unmarshal(f.Params, &q))
	require.That(t, f.Method == proto.MethodWorktreesList && q.Cwd == "/project", f)
	noQueuedRequest(t, d)
}

func pickTree(t *testing.T, m *Model, d *fakeDaemon) {
	t.Helper()
	openTrees(t, m, d)
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.cur.cwd == "/trees/one" && m.opts.Cwd == "/project" && m.cur.draftOnly() && !m.cur.empty())
	var preview proto.ModelsPreviewParams
	var git proto.FSGitParams
	for _, f := range queued(d) {
		switch f.Method {
		case proto.MethodModelsPreview:
			require.NoError(t, json.Unmarshal(f.Params, &preview))
		case proto.MethodFSGit:
			require.NoError(t, json.Unmarshal(f.Params, &git))
		default:
			t.Fatalf("unexpected request %s", f.Method)
		}
	}
	require.That(t, preview.Cwd == m.cur.cwd && git.Cwd == m.cur.cwd, preview, git)
	mustContain(t, m, "/project", "one ⌄")
	mustNotContain(t, m, "/trees/one")
}

func TestDraftWorktreeNames(t *testing.T) {
	m, d := treeFixture(t)
	m.cur.setDraftTarget(m.opts.Cwd, "/trees/docs-guide")
	d.on(proto.MethodWorktreesList, fixedReply(proto.WorktreesListResult{Worktrees: []proto.Worktree{
		{Cwd: "/canonical", Branch: "main"},
		{Cwd: "/trees/docs-guide", Branch: "docs/guide"},
		{Cwd: "/trees/review", Head: "abc1234"},
	}}, nil))
	drain(t, m, m.openDraftTree(""))
	p := m.top()
	require.That(t, p != nil && len(p.options) == 4, "missing worktree picker")
	for i, want := range []string{"New worktree…", "Main workspace", "docs-guide ✓", "review"} {
		got := p.options[i].displayLabel()
		require.Thatf(t, got == want, "option %d: got %q, want %q", i, got, want)
	}
}

func TestDraftWorktreeSearch(t *testing.T) {
	m, d := treeFixture(t)
	m.projects = []proto.Project{{Name: "Studio", Cwd: "/project"}}
	d.on(proto.MethodWorktreesList, fixedReply(proto.WorktreesListResult{Worktrees: []proto.Worktree{
		{Cwd: "/project", Branch: "main"},
		{Cwd: "/trees/main", Branch: "topic"},
		{Cwd: "/trees/docs-guide", Branch: "docs/guide"},
	}}, nil))
	for _, query := range []string{"docs/gu", "trees"} {
		drain(t, m, m.openDraftTree(""))
		typeText(t, m, query)
		mustNotContain(t, m, "docs-guide", "Main workspace")
		press(t, m, key(tea.KeyEsc))
	}
	drain(t, m, m.openDraftTree(""))
	typeText(t, m, "CS-Gu")
	mustContain(t, m, "docs-guide")
	mustNotContain(t, m, "Main workspace")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur.cwd == "/trees/docs-guide" && m.cur.draftProject() == "/project")
	m.git.cwd, m.git.status = m.cur.cwd, &view.GitStatus{Branch: "docs/guide"}
	mustContain(t, m, "Studio ⌄", "/project", "docs-guide ⌄")
	mustNotContain(t, m, "/trees/docs-guide", "docs/guide ⌄")
	drain(t, m, m.openDraftTree(""))
	typeText(t, m, "main")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur.cwd == "/trees/main", "prefer exact name over Main workspace")
}

func TestDraftWorktreeDuplicateNames(t *testing.T) {
	m, d := treeFixture(t)
	d.on(proto.MethodWorktreesList, fixedReply(proto.WorktreesListResult{Worktrees: []proto.Worktree{
		{Cwd: "/project"}, {Cwd: "/a/review"}, {Cwd: "/b/review"},
	}}, nil))
	drain(t, m, m.openDraftTree(""))
	typeText(t, m, "review")
	mustContain(t, m, "review (/a/review)", "review (/b/review)")
	require.That(t, m.top().options[0].disabled, "an existing name cannot be created again")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() != nil && m.cur.cwd == "/project", "ambiguous input requires an explicit choice")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.cur.cwd == "/b/review")
	mustContain(t, m, "review (/b/review) ⌄")
}

func TestDraftWorktreeMissing(t *testing.T) {
	m, d := treeFixture(t)
	m.cur.setDraftTarget(m.opts.Cwd, "/trees/removed")
	m.git.status = nil
	mustContain(t, m, "removed ⌄")
	r := m.lay.draftWorktree
	clickAt(t, m, m.lay.mainX+r.x, r.y)
	mustContain(t, m, "The selected worktree is missing.", "Main workspace")
	expect(t, d, proto.MethodWorktreesList, nil)
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur.cwd == "/project" && m.cur.projectCwd == "")
}

func TestDraftWorktreeCreateFromSearch(t *testing.T) {
	m, d := treeFixture(t)
	openTrees(t, m, d)
	typeText(t, m, "fix-login")
	mustContain(t, m, "New worktree", "fix-login")
	mustNotContain(t, m, "Main workspace")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "Create and use", "/trees/fix-login")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.cur.cwd == "/project" && m.top() == nil)
	noQueuedRequest(t, d)
}

func TestDraftWorktreeClick(t *testing.T) {
	m, d := treeFixture(t)
	typeText(t, m, "unsent")
	m.git.cwd, m.git.status = m.cur.cwd, &view.GitStatus{Branch: "main"}
	checkGeometry(t, m, 106, 36)
	for y, row := range rowsOf(m) {
		before, _, ok := strings.Cut(row, "Main workspace ⌄")
		if !ok {
			continue
		}
		x := ansi.StringWidth(before)
		end := x + ansi.StringWidth("Main workspace ⌄") - 1
		require.That(t, m.pointerShapeAt(x, y) == pointerHand && m.pointerShapeAt(end, y) == pointerHand)
		clickAt(t, m, end, y)
		require.That(t, m.top() != nil && len(m.top().options) == 3)
		expect(t, d, proto.MethodWorktreesList, nil)
		noQueuedRequest(t, d)
		press(t, m, key(tea.KeyEsc))
		m.git.status = nil
		m.View()
		require.That(t, m.pointerShapeAt(x, y) != pointerHand)
		clickAt(t, m, x, y)
		noQueuedRequest(t, d)
		return
	}
	t.Fatal("draft worktree not rendered")
}

func TestDraftWorktreePopulatedClick(t *testing.T) {
	for _, input := range []string{"keep ", "/worktree"} {
		t.Run(input, func(t *testing.T) {
			m, _ := treeFixture(t)
			a := m.cur
			typeText(t, m, input)
			want := input
			if input != "/worktree" {
				stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}})
				press(t, m, pasteKey(m))
				want += "[image1]"
			}
			m.git.cwd, m.git.status = a.cwd, &view.GitStatus{Branch: "main"}
			checkGeometry(t, m, 106, 36)
			r := m.lay.draftWorktree
			require.That(t, m.lay.draftProject.w > 0 && r.w > 0, r)
			clickAt(t, m, m.lay.mainX+r.x, r.y)
			require.That(t, m.top() != nil && m.top().tag == "worktree")
			press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
			require.That(t, m.cur == a && a.cwd == "/trees/one" && a.editor.Value() == want, a.editor.Value())
			if input != "/worktree" {
				require.That(t, len(a.images) == 1 && a.images[0] == imgA)
				a.editor.Update("tui.editor.undo", tea.KeyPressMsg{})
				require.That(t, a.editor.Value() == input, a.editor.Value())
			}
		})
	}
}

func TestDraftWorktreeGuard(t *testing.T) {
	for _, state := range []string{"live", "pending", "args", "offline"} {
		t.Run(state, func(t *testing.T) {
			m, d := treeFixture(t)
			text := "/worktree"
			switch state {
			case "live":
				m.cur.session, m.cur.ready = "live", true
			case "pending":
				m.cur.sending = true
			case "args":
				text += "\nkeep this"
			case "offline":
				m.dropConnection()
			}
			m.cur.setDraft(text)
			drain(t, m, m.send())
			require.That(t, m.cur.editor.Value() == text && m.top() == nil && m.toast.text != "", m.toast)
			noQueuedRequest(t, d)
		})
	}
}

func TestDraftWorktreeCompletionKeepsArguments(t *testing.T) {
	m, d := treeFixture(t)
	const text = "/worktree x"
	m.cur.setDraft(text)
	press(t, m, key(tea.KeyLeft), key(tea.KeyLeft))
	require.That(t, m.cur.comp.visible())
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur.editor.Value() == text && m.top() == nil)
	noQueuedRequest(t, d)
}

func TestDraftWorktreeRouting(t *testing.T) {
	m, d := treeFixture(t)
	require.That(t, strings.Contains(m.helpText(), "/worktree"))
	items := m.slashItems(m.cur, "worktree")
	require.That(t, len(items) > 0 && items[0].label == "/worktree", items)
	pickTree(t, m, d)
	typeText(t, m, "@abc")
	var files proto.FSFilesParams
	expect(t, d, proto.MethodFSFiles, &files)
	require.That(t, files.Cwd == m.cur.cwd && files.Session == "")
	noQueuedRequest(t, d)
	m.cur.setDraft("hello")
	first := m.send()
	drain(t, m, m.send())
	noQueuedRequest(t, d)
	drain(t, m, first)
	var n proto.SessionNewParams
	f := req(t, d)
	require.NoError(t, json.Unmarshal(f.Params, &n))
	require.That(t, f.Method == proto.MethodSessionNew && n.Cwd == "/trees/one" && n.ProjectCwd == "/project" && n.RouteID == "m1", f, n)
	p := firstSubscribedSubmit(t, d)
	require.That(t, p.Text == "hello" && p.RouteID == n.RouteID && p.OperationID != "" && m.opts.Cwd == "/project")
	mustNotContain(t, m, "▄████▄", "project ⌄")
}

func TestDraftWorktreePlainProject(t *testing.T) {
	m, d := treeFixture(t)
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeConflict}))
	m.cur.setDraft("plain")
	drain(t, m, m.send())
	n := nextParams[proto.SessionNewParams](t, d, proto.MethodSessionNew)
	require.That(t, n.Cwd == "/project" && n.ProjectCwd == "" && m.cur.draftOnly(), n)
	noQueuedRequest(t, d)
}

func TestDraftWorktreeRejected(t *testing.T) {
	for _, code := range []string{proto.CodeNotFound, proto.CodeBadRequest, proto.CodeConflict} {
		t.Run(code, func(t *testing.T) {
			m, d := treeFixture(t)
			pickTree(t, m, d)
			d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: code}))
			a := m.cur
			a.setDraft("keep this [image1]")
			a.images = []view.Image{imgA}
			drain(t, m, m.send())
			n := nextParams[proto.SessionNewParams](t, d, proto.MethodSessionNew)
			noQueuedRequest(t, d)
			require.That(t, a.draftOnly() && m.sideChoices().draft == a)
			require.That(t, !a.sending && a.editor.Value() == "keep this [image1]" && len(a.images) == 1 && a.images[0] == imgA && a.cwd == "/trees/one" && a.projectCwd == "/project")
			require.That(t, n.ProjectCwd == "/project" && n.Cwd == a.cwd, n)
		})
	}
}

func TestDraftWorktreeRejectedWithNewInput(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	x := m.cur
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeBadRequest}))
	x.setDraft("first [image1]")
	x.images = []view.Image{imgA}
	create := m.send()
	x.setDraft("second [image1]")
	x.images = []view.Image{imgB}
	drain(t, m, create)
	n := nextParams[proto.SessionNewParams](t, d, proto.MethodSessionNew)
	require.That(t, n.Cwd == "/trees/one" && n.ProjectCwd == "/project")
	drain(t, m, m.newDraft())
	require.That(t, m.cur == x && x.editor.Value() == "first [image1]" && len(x.images) == 1 && x.images[0] == imgA)
	noQueuedRequest(t, d)
}

func TestDraftWorktreeWithInput(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	a := m.cur
	a.setDraft("unsent")
	drain(t, m, m.openDraftTree(""))
	require.That(t, m.cur == a && a.editor.Value() == "unsent" && m.top() != nil)
	press(t, m, key(tea.KeyEnter))
	require.That(t, a.cwd == "/project" && a.editor.Value() == "unsent")
	for _, f := range queued(d) {
		require.That(t, f.Method == proto.MethodWorktreesList || f.Method == proto.MethodModelsPreview || f.Method == proto.MethodFSGit, f)
	}
}

func TestDraftWorktreeDismissedPicker(t *testing.T) {
	m, d := treeFixture(t)
	openTrees(t, m, d)
	m.projectsKnown = true
	drain(t, m, m.openProjectPicker())
	require.That(t, req(t, d).Method == proto.MethodProjectsList)
	press(t, m, key(tea.KeyEscape))
	require.That(t, !m.hasOverlay())
	openTrees(t, m, d)
}

func TestDraftWorktreeNavigation(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	a := m.cur
	a.setDraft("keep [image1]")
	a.images = []view.Image{imgA}
	require.That(t, m.sideChoices().draft == a)
	m.setDraftCwd("/trees/one")
	require.That(t, m.cur == a && a.cwd == "/trees/one" && a.projectCwd == "")
	m.setDraftCwd("/project")
	drain(t, m, m.newDraft())
	require.That(t, m.cur == a && a.unlisted() && a.cwd == "/project" && a.projectCwd == "" && a.editor.Value() == "keep [image1]" && len(a.images) == 1 && a.images[0] == imgA)
	// The mouse selector is available, but the command still rejects attachments.
	m.git.cwd, m.git.status = a.cwd, &view.GitStatus{Branch: "main"}
	m.View()
	require.That(t, m.lay.draftWorktree.w > 0)
	drain(t, m, m.openDraftTree(""))
	require.That(t, m.top() == nil && m.tree == nil && a.cwd == "/project" && a.editor.Value() == "keep [image1]" && a.images[0] == imgA)
	a.clearImages()
	a.setDraft("")
	open := func() {
		m.git.cwd, m.git.status = a.cwd, &view.GitStatus{Branch: "main"}
		m.View()
		r := m.lay.draftWorktree
		require.That(t, r.w > 0)
		clickAt(t, m, m.lay.mainX+r.x, r.y)
		require.That(t, m.cur == a && m.top() != nil && m.top().tag == "worktree")
	}
	open()
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, a.cwd == "/trees/one")
	open()
	press(t, m, key(tea.KeyEscape))
	require.That(t, a.cwd == "/trees/one")
	open()
	press(t, m, key(tea.KeyEnter))
	require.That(t, a.cwd == "/project" && a.draftOnly())
}

func TestDraftWorktreeSwitchRefresh(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	for _, dir := range []string{"/other", "/project"} {
		drain(t, m, m.setProject(dir))
		var git, models int
		for _, f := range queued(d) {
			switch f.Method {
			case proto.MethodFSGit, proto.MethodModelsPreview:
				var p proto.FSGitParams
				require.NoError(t, json.Unmarshal(f.Params, &p))
				require.That(t, p.Cwd == m.cur.cwd, f.Method, p.Cwd)
				if f.Method == proto.MethodFSGit {
					git++
				} else {
					models++
				}
			case proto.MethodSessionsList, proto.MethodSessionsDirs:
			default:
				t.Fatalf("unexpected %s", f.Method)
			}
		}
		require.That(t, git == 1 && models == 1, dir, git, models)
		require.That(t, m.cur.cwd == dir && m.cur.projectCwd == "")
	}
}

func TestDraftWorktreeStaleList(t *testing.T) {
	m, d := treeFixture(t)
	m.cur.setDraft("/worktree")
	list := m.send()
	m.cur.setDraft("next")
	drain(t, m, list)
	require.That(t, req(t, d).Method == proto.MethodWorktreesList)
	require.That(t, m.top() == nil && m.cur.editor.Value() == "next")
	noQueuedRequest(t, d)
}

func TestDraftWorktreeCreate(t *testing.T) {
	for _, mode := range []string{"cancel", "defaults", "overrides", "unknown", "disconnect", "stale"} {
		t.Run(mode, func(t *testing.T) {
			m, d := treeFixture(t)
			d.on(proto.MethodWorktreesCreate, func(proto.Frame) (any, *proto.Error) {
				if mode == "unknown" {
					return nil, &proto.Error{Code: proto.CodeUnknown}
				}
				return proto.Worktree{Cwd: "/actual", Branch: "topic"}, nil
			})
			openTrees(t, m, d)
			press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
			typeText(t, m, "topic")
			press(t, m, key(tea.KeyEnter))
			mustContain(t, m, "HEAD", "/trees/topic", "uncommitted")
			want := proto.WorktreeCreateParams{Cwd: "/project", Name: "topic"}
			if mode == "overrides" {
				want.Branch, want.Base, want.Path = "feat/new", "v1", "/other path"
				for i, v := range []string{want.Branch, want.Base, want.Path} {
					m.top().selected = i + 1
					press(t, m, key(tea.KeyEnter))
					typeText(t, m, v)
					press(t, m, key(tea.KeyEnter))
				}
			}
			noQueuedRequest(t, d)
			if mode == "cancel" {
				press(t, m, key(tea.KeyEscape))
				noQueuedRequest(t, d)
				require.That(t, m.cur.cwd == "/project")
				return
			}
			review := m.top()
			create := m.update(key(tea.KeyEnter))
			drain(t, m, review.choose(m, review.options[0])) // duplicate confirmation
			m.cur.setDraft("next")
			drain(t, m, m.send())
			noQueuedRequest(t, d)
			if mode == "disconnect" {
				require.That(t, create() == nil)
				require.That(t, req(t, d).Method == proto.MethodWorktreesCreate)
				m.dropConnection()
				require.That(t, strings.Contains(m.toast.text, "unknown") && m.cur.editor.Value() == "next", m.toast)
				return
			}
			if mode == "stale" {
				m.setDraftCwd("/other")
				m.setDraftCwd("/project")
			}
			drain(t, m, create)
			var got proto.WorktreeCreateParams
			f := req(t, d)
			require.NoError(t, json.Unmarshal(f.Params, &got))
			require.That(t, f.Method == proto.MethodWorktreesCreate && got == want, f, got)
			require.That(t, m.cur.draftOnly() && m.opts.Cwd == "/project" && m.cur.editor.Value() == "next")
			if mode == "stale" {
				require.That(t, m.cur.cwd == "/project")
				noQueuedRequest(t, d)
			} else if mode == "unknown" {
				require.That(t, m.cur.cwd == "/project" && strings.Contains(m.toast.text, "unknown"), m.toast)
				noQueuedRequest(t, d)
			} else {
				require.That(t, m.cur.cwd == "/actual")
				mustContain(t, m, "project ⌄", "/project", "actual ⌄")
				for _, f := range queued(d) {
					require.That(t, f.Method == proto.MethodModelsPreview || f.Method == proto.MethodFSGit, f)
				}
			}
		})
	}
}

func TestDraftWorktreeOverwrite(t *testing.T) {
	for _, mode := range []string{"cancel", "confirm", "stale", "path conflict"} {
		t.Run(mode, func(t *testing.T) {
			m, d := treeFixture(t)
			old := strings.Repeat("a", 40)
			d.on(proto.MethodWorktreesCreate, func(proto.Frame) (any, *proto.Error) {
				if mode == "path conflict" {
					return nil, &proto.Error{Code: proto.CodeConflict}
				}
				return nil, &proto.Error{Code: proto.CodeConflict, BranchHead: old}
			})
			openTrees(t, m, d)
			press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
			typeText(t, m, "topic")
			press(t, m, key(tea.KeyEnter))
			want := proto.WorktreeCreateParams{Cwd: "/project", Name: "topic"}
			branch := want.Name
			if mode == "confirm" {
				branch = "feat/old"
				want.Branch = branch
				m.top().selected = 1
				press(t, m, key(tea.KeyEnter))
				typeText(t, m, branch)
				press(t, m, key(tea.KeyEnter))
			}
			press(t, m, key(tea.KeyEnter))
			var got proto.WorktreeCreateParams
			require.NoError(t, json.Unmarshal(req(t, d).Params, &got))
			require.That(t, got == want, got)
			noQueuedRequest(t, d)
			if mode == "path conflict" {
				require.That(t, m.top() == nil)
				return
			}
			mustContain(t, m, "Overwrite", branch, "aaaaaaa", "HEAD", "Commits", "may be lost")
			if mode == "stale" {
				m.cur.setDraft("changed")
			}
			if mode != "cancel" {
				press(t, m, key(tea.KeyUp))
			}
			d.on(proto.MethodWorktreesCreate, func(proto.Frame) (any, *proto.Error) {
				return proto.Worktree{Cwd: "/trees/topic", Branch: "feat/old"}, nil
			})
			press(t, m, key(tea.KeyEnter))
			if mode != "confirm" {
				noQueuedRequest(t, d)
				require.That(t, m.cur.cwd == "/project")
				return
			}
			want.OverwriteBranchHead = old
			var confirmed proto.WorktreeCreateParams
			require.NoError(t, json.Unmarshal(req(t, d).Params, &confirmed))
			require.That(t, confirmed == want && m.cur.cwd == "/trees/topic", confirmed)
		})
	}
}

func TestDraftWorktreeOverwriteShortScreen(t *testing.T) {
	for _, tc := range []struct {
		lang   i18n.Language
		cancel string
		risks  []string
		stale  bool
	}{
		{lang: i18n.English, cancel: "Cancel", risks: []string{"Commits", "unique to this branch", "lost."}},
		{lang: i18n.Chinese, cancel: "取消", risks: []string{"仅在该分支上的提交", "可能丢失"}},
		{lang: i18n.English, cancel: "Cancel", risks: []string{"Commits", "unique to this branch", "lost."}, stale: true},
	} {
		name := string(tc.lang)
		if tc.stale {
			name += "-stale"
		}
		t.Run(name, func(t *testing.T) {
			m, d := treeFixture(t)
			m.setLanguage(tc.lang)
			m.update(tea.WindowSizeMsg{Width: 40, Height: 10})
			old := strings.Repeat("a", 40)
			d.on(proto.MethodWorktreesCreate, func(proto.Frame) (any, *proto.Error) {
				return nil, &proto.Error{Code: proto.CodeConflict, BranchHead: old}
			})
			openTrees(t, m, d)
			press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
			typeText(t, m, "topic")
			press(t, m, key(tea.KeyEnter), key(tea.KeyEnter))
			expect(t, d, proto.MethodWorktreesCreate, nil)
			noQueuedRequest(t, d)

			p := m.top()
			require.That(t, p != nil && p.tag == "worktree" && p.kind == kindConfirm)
			seen := screen(m)
			require.That(t, p.options[p.selected].value == "no", "default must be Cancel", p.selected, p.options)
			require.That(t, !p.messageEnd && p.options[1].disabled && strings.Contains(seen, tc.cancel) && strings.Contains(seen, "Shift+↑↓"), seen)

			// Unread confirmation must be blocked via shortcut, keyboard, and click.
			press(t, m, key('y'), key(tea.KeyRight), key(tea.KeyEnter))
			if g := m.lay.popup; g.actionButtons[1].w > 0 {
				drain(t, m, m.popupClick(p, g, g.x+g.actionButtons[1].x, g.y+g.actionButtons[1].y))
			}
			noQueuedRequest(t, d)
			require.That(t, m.top() == p)

			// Even when too small for the review frame, confirming stays disabled.
			m.update(tea.WindowSizeMsg{Width: 30, Height: 8})
			screen(m)
			require.That(t, !p.messageEnd && p.options[1].disabled)
			press(t, m, key('y'), key(tea.KeyEnter))
			noQueuedRequest(t, d)
			require.That(t, m.top() == p)

			m.update(tea.WindowSizeMsg{Width: 40, Height: 10})
			seen = screen(m)
			for range 20 {
				if p.messageEnd {
					break
				}
				press(t, m, key(tea.KeyDown, tea.ModShift))
				seen += "\n" + screen(m)
			}
			require.That(t, p.messageEnd && !p.options[1].disabled, seen)
			for _, want := range append([]string{"topic", old[:12], "HEAD"}, tc.risks...) {
				require.That(t, strings.Contains(seen, want), want, seen)
			}

			d.on(proto.MethodWorktreesCreate, func(proto.Frame) (any, *proto.Error) {
				return proto.Worktree{Cwd: "/trees/topic", Branch: "topic"}, nil
			})
			if tc.stale {
				m.cur.setDraft("changed")
			}
			press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
			if tc.stale {
				noQueuedRequest(t, d)
				require.That(t, m.cur.cwd == "/project")
				return
			}
			var confirmed proto.WorktreeCreateParams
			require.NoError(t, json.Unmarshal(req(t, d).Params, &confirmed))
			require.That(t, confirmed.OverwriteBranchHead == old && m.cur.cwd == "/trees/topic", confirmed)
		})
	}
}

func TestDraftWorktreeStalePreview(t *testing.T) {
	m, d := treeFixture(t)
	x := m.cur
	old := m.fetchFooterPreview(x)
	m.setDraftCwd("/other")
	next := m.fetchFooterPreview(x)
	d.on(proto.MethodModelsPreview, fixedReply(nil, &proto.Error{Code: proto.CodeBadRequest}))
	drain(t, m, old)
	require.That(t, x.footer.previewing && !x.footer.failed)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{{RouteID: "new", BackendID: "pi", Available: true}}}, nil))
	drain(t, m, next)
	r, _ := m.nextRoute(x)
	require.That(t, !x.footer.previewing && !x.footer.failed && r.RouteID == "new")
}

func TestDraftWorktreeBehindSession(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	draft := m.cur
	draft.setDraft("new [image1]")
	draft.images = []view.Image{imgA}
	draft.footer.previewing = true
	live := focusLive(t, m, d, "live")
	live.setDraft("session [image1]")
	live.images = []view.Image{imgB}
	cwd := live.cwd
	drain(t, m, m.setProject("/other"))
	require.That(t, m.cur == live && live.cwd == cwd && live.editor.Value() == "session [image1]" && len(live.images) == 1 && live.images[0] == imgB)
	drain(t, m, m.newDraft())
	require.That(t, m.cur == draft && draft.cwd == "/other" && draft.projectCwd == "" && !draft.footer.previewing)
	require.That(t, draft.editor.Value() == "new [image1]" && len(draft.images) == 1 && draft.images[0] == imgA)
	for _, f := range queued(d) {
		require.That(t, f.Method != proto.MethodWorktreesList && f.Method != proto.MethodSessionNew && f.Method != proto.MethodSessionSubmit, f.Method)
	}
}

func TestDraftWorktreeHeldInput(t *testing.T) {
	for _, state := range []string{"unsent", "uncertain"} {
		t.Run(state, func(t *testing.T) {
			m, d := treeFixture(t)
			pickTree(t, m, d)
			old := m.cur
			held := map[string]echo{"op": {draft: "held [image1]", images: []view.Image{imgA}}}
			switch state {
			case "unsent":
				old.unsent = held
			case "uncertain":
				old.uncertain = held
			}
			old.setDraft("later")
			d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeBadRequest}))
			drain(t, m, m.send())
			if state == "uncertain" {
				next := nextParams[proto.SessionNewParams](t, d, proto.MethodSessionNew)
				require.That(t, next.Cwd == "/trees/one" && next.ProjectCwd == "/project", next)
			}
			noQueuedRequest(t, d)
			m.setDraftCwd("/other")
			drain(t, m, m.newDraft())
			require.That(t, m.cur != old && m.cur.cwd == "/other" && m.cur.editor.Value() == "")
			require.That(t, old.cwd == "/trees/one" && old.projectCwd == "/project" && old.editor.Value() == "later")
			require.That(t, len(sessionTabs(m)) == 1 && sessionTabs(m)[0] == old)
			require.That(t, len(old.unsent)+len(old.uncertain) == 1 && held["op"].draft == "held [image1]")
		})
	}
}

func TestDraftWorktreeDeliveryIsolation(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	origin := m.cur
	origin.setDraft("first [image1]")
	origin.images = []view.Image{imgA}
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeBadRequest}))
	create := m.send()
	require.That(t, origin.creating)
	m.setDraftCwd("/other")
	drain(t, m, m.newDraft())
	next := m.cur
	require.That(t, next != origin && next.cwd == "/other" && next.editor.Value() == "")
	next.setDraft("later")
	for _, f := range queued(d) {
		require.That(t, f.Method == proto.MethodFSGit || f.Method == proto.MethodModelsPreview, f)
	}
	drain(t, m, create)
	n := nextParams[proto.SessionNewParams](t, d, proto.MethodSessionNew)
	require.That(t, n.Cwd == "/trees/one" && n.ProjectCwd == "/project")
	require.That(t, origin.editor.Value() == "first [image1]" && len(origin.images) == 1 && origin.images[0] == imgA)
	drain(t, m, m.newDraft())
	require.That(t, m.cur == next && next.editor.Value() == "later" && len(next.images) == 0)
	require.That(t, len(sessionTabs(m)) == 1 && sessionTabs(m)[0] == origin)
	noQueuedRequest(t, d)

	// The recovered card must not offer a picker that would retarget New.
	press(t, m, key('1', tea.ModCtrl))
	require.That(t, m.cur == origin && m.newEditor() == next)
	mustContain(t, m, origin.cwd)
	require.That(t, m.lay.draftProject.w == 0, m.lay.draftProject)
}
