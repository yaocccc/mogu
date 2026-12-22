package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func treeFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	m, d := modelFixture(t)
	m.setLanguage("en")
	m.cur.home = false
	seedDraft(m)
	previewFixture(d)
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
	drain(t, m, m.send(false))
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
	mustContain(t, m, "/trees/one")
}

func TestDraftWorktreeGuard(t *testing.T) {
	for _, state := range []string{"live", "pending", "receipt", "args", "offline"} {
		t.Run(state, func(t *testing.T) {
			m, d := treeFixture(t)
			text := "/worktree"
			switch state {
			case "live":
				m.cur.session, m.cur.ready = "live", true
			case "pending":
				m.cur.sending = true
			case "receipt":
				m.cur.creationID = "old"
			case "args":
				text += "\nkeep this"
			case "offline":
				m.dropConnection()
			}
			m.cur.setDraft(text)
			drain(t, m, m.send(false))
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
	first := m.send(false)
	drain(t, m, m.send(false))
	noQueuedRequest(t, d)
	drain(t, m, first)
	require.That(t, req(t, d).Method == proto.MethodWorktreesList)
	var n proto.SessionNewParams
	f := req(t, d)
	require.NoError(t, json.Unmarshal(f.Params, &n))
	require.That(t, f.Method == proto.MethodSessionNew && n.Cwd == "/trees/one" && n.ProjectCwd == "/project" && n.RouteID == "m1" && n.CreationID != "", f, n)
	p := firstSubscribedSubmit(t, d)
	require.That(t, p.Text == "hello" && p.RouteID == n.RouteID && p.OperationID != "" && m.opts.Cwd == "/project")
}

func TestDraftWorktreePlainProject(t *testing.T) {
	m, d := treeFixture(t)
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeConflict}))
	m.cur.setDraft("plain")
	drain(t, m, m.send(false))
	n := nextParams[proto.SessionNewParams](t, d, proto.MethodSessionNew)
	require.That(t, n.Cwd == "/project" && n.ProjectCwd == "" && n.CreationID != "" && m.cur.creationID == n.CreationID, n)
	noQueuedRequest(t, d)
}

func TestDraftWorktreeRejected(t *testing.T) {
	for _, code := range []string{proto.CodeNotFound, proto.CodeBadRequest, proto.CodeConflict} {
		t.Run(code, func(t *testing.T) {
			m, d := treeFixture(t)
			pickTree(t, m, d)
			m.trees.started = true // unchanged preflight must not restart Recents
			d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: code}))
			a := m.cur
			a.setDraft("keep this")
			drain(t, m, m.send(false))
			list := nextParams[proto.WorktreesListParams](t, d, proto.MethodWorktreesList)
			n := nextParams[proto.SessionNewParams](t, d, proto.MethodSessionNew)
			noQueuedRequest(t, d)
			// A creation ID conflict isn't a rejection of the checkout. Its
			// original receipt must stay addressable, just as for a plain draft.
			if code == proto.CodeConflict {
				require.That(t, a.creationID == n.CreationID, a.creationID)
			} else {
				require.That(t, a.draftOnly(), a.creationID)
			}
			require.That(t, !a.sending && a.editor.Value() == "keep this" && a.cwd == "/trees/one" && a.projectCwd == "/project", a.creationID)
			require.That(t, list.Cwd == "/project" && n.ProjectCwd == list.Cwd && n.Cwd == a.cwd && n.CreationID != "", list, n)
		})
	}
}

func TestDraftWorktreeHomeSlash(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	a := m.cur
	a.setDraft("unsent")
	drain(t, m, m.goHome())
	typeText(t, m, "/worktree")
	press(t, m, key(tea.KeyEnter))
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
	require.That(t, m.sideChoices().draft == a)
	drain(t, m, m.setDraftCwd("/trees/one"))
	require.That(t, m.cur != a && m.cur.cwd == "/trees/one")
	drain(t, m, m.setDraftCwd("/project"))
	drain(t, m, m.goHome())
	require.That(t, m.cur == a && a.home)
	drain(t, m, m.newDraft())
	require.That(t, m.cur == a && !a.home && a.cwd == "/trees/one")
	queued(d)
	openTrees(t, m, d)
	press(t, m, key(tea.KeyEscape))
	require.That(t, a.cwd == "/trees/one")
	openTrees(t, m, d)
	press(t, m, key(tea.KeyEnter))
	require.That(t, a.cwd == "/project" && a.draftOnly())
}

func TestDraftWorktreeSwitchRefresh(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	for _, dir := range []string{"/other", "/project"} {
		drain(t, m, m.setProject(dir))
		var git, models, discovery int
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
			case proto.MethodWorktreesList:
				q, err := decode[proto.WorktreesListParams](f.Params)
				require.NoError(t, err)
				require.That(t, dir == "/project" && q.Cwd == dir, q)
				discovery++
			default:
				t.Fatalf("unexpected %s", f.Method)
			}
		}
		require.That(t, git == 1 && models == 1, dir, git, models)
		if dir == "/project" {
			require.That(t, discovery == 1, discovery)
		}
	}
	require.That(t, m.cur.cwd == "/trees/one")
}

func TestDraftWorktreeStaleList(t *testing.T) {
	m, d := treeFixture(t)
	m.cur.setDraft("/worktree")
	list := m.send(false)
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
			press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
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
			drain(t, m, m.send(false))
			noQueuedRequest(t, d)
			if mode == "disconnect" {
				require.That(t, create() == nil)
				require.That(t, req(t, d).Method == proto.MethodWorktreesCreate)
				m.dropConnection()
				require.That(t, strings.Contains(m.toast.text, "unknown") && m.cur.editor.Value() == "next", m.toast)
				return
			}
			if mode == "stale" {
				drain(t, m, m.setDraftCwd("/other"))
				drain(t, m, m.setDraftCwd("/project"))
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
				for _, f := range queued(d) {
					require.That(t, f.Method == proto.MethodModelsPreview || f.Method == proto.MethodFSGit, f)
				}
			}
		})
	}
}

func TestDraftWorktreeCheckFailsClosed(t *testing.T) {
	for _, mode := range []string{"missing", "error", "edited", "switched", "receipt", "route", "root"} {
		t.Run(mode, func(t *testing.T) {
			m, d := treeFixture(t)
			pickTree(t, m, d)
			a := m.cur
			a.setDraft("hold")
			check := m.send(false)
			want := "hold"
			switch mode {
			case "missing", "error":
				d.on(proto.MethodWorktreesList, func(proto.Frame) (any, *proto.Error) {
					if mode == "error" {
						return nil, &proto.Error{Code: proto.CodeBusy}
					}
					return proto.WorktreesListResult{Worktrees: []proto.Worktree{{Cwd: "/project"}}}, nil
				})
			case "edited":
				want = "different"
				a.setDraft(want)
			case "switched":
				drain(t, m, m.setDraftCwd("/elsewhere"))
				drain(t, m, m.setDraftCwd("/project"))
				queued(d)
			case "route":
				a.draftRoute = "m2"
			case "root":
				d.on(proto.MethodWorktreesList, func(proto.Frame) (any, *proto.Error) {
					return proto.WorktreesListResult{Worktrees: []proto.Worktree{{Cwd: a.cwd}}}, nil
				})
			case "receipt":
				a.creationID = "other"
			}
			drain(t, m, check)
			require.That(t, req(t, d).Method == proto.MethodWorktreesList)
			noQueuedRequest(t, d)
			if mode == "receipt" {
				require.That(t, a.creationID == "other")
			}
			require.That(t, a.editor.Value() == want && !a.sending && !a.creating && a.cwd == "/trees/one")
		})
	}
}
