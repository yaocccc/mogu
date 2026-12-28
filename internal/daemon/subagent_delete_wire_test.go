//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func confirmGroup(t *testing.T, w *wire, params proto.SessionsDeleteParams, count int) proto.SessionsDeleteParams {
	t.Helper()
	failure := w.wait(w.send(proto.MethodSessionsDelete, params), nil)
	require.That(t, failure != nil && failure.Code == proto.CodeConflict && failure.Reason == "confirm_subagents", failure)
	require.That(t, failure.SubagentCount == count && failure.DeleteSubagents != "", failure)
	params.DeleteSubagents = failure.DeleteSubagents
	return params
}

func idleDeletionPair(t *testing.T) (delegateControl, proto.SessionMeta, proto.OperationStatus) {
	t.Helper()
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent)
	child := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
	e.await(t, child.OperationID, "completed")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")
	return e, parent, child
}

func TestDeleteDelegatedSessionKeepsWorktree(t *testing.T) {
	e := newDelegateParent(t, false, worktreeRepo(t))
	parent := e.awaitPublished(t, e.parent)
	child := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
	e.await(t, child.OperationID, "completed")
	meta := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: child.LogicalID}).Session
	require.That(t, meta.Cwd == parent.Cwd && meta.ProjectCwd == parent.ProjectCwd && meta.Cwd != meta.ProjectCwd, meta)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")
	// Even a stale client cannot remove the shared checkout via a retained child.
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, 1)
	del.KeepSubagents = del.DeleteSubagents
	requireDeleteReason(t, e.w, del, "subagents_changed")
	del.DeleteSubagents = ""
	e.w.call(proto.MethodSessionsDelete, del, nil)
	dirty := filepath.Join(meta.Cwd, "untracked")
	require.NoError(t, os.WriteFile(dirty, []byte("local"), 0600))
	result := callResult[proto.SessionsDeleteResult](e.w, proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: child.LogicalID, RemoveWorktree: meta.Cwd})
	require.That(t, !result.WorktreeRemoved, result)
	requireMemberDeleted(t, meta.File)
	_, err := os.Stat(dirty)
	require.NoError(t, err)
}

func TestDeleteSubagentWorktrees(t *testing.T) {
	for _, name := range []string{"children", "both", "keep", "changed", "locked"} {
		t.Run(name, func(t *testing.T) {
			repo := worktreeRepo(t)
			e := newDelegateParent(t, false, repo)
			parent := e.awaitPublished(t, e.parent)
			op := e.dispatch(t, "create_subagent", map[string]any{"profile": "worker", "title": "Worker", "prompt": "done", "worktree": true})
			e.await(t, op.OperationID, "completed")
			child := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: op.LogicalID}).Session
			require.That(t, child.ProjectCwd == repo && child.Cwd != parent.Cwd && child.Cwd != repo, child)
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
			e.await(t, "initial", "failed")
			e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: op.LogicalID}, nil)
			dirty := filepath.Join(child.Cwd, "untracked")
			require.NoError(t, os.WriteFile(dirty, []byte("local"), 0600))
			branch := strings.TrimSpace(gitRun(t, child.Cwd, "branch", "--show-current"))
			del := proto.SessionsDeleteParams{LogicalID: parent.LogicalID}
			failure := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil)
			require.That(t, failure != nil && failure.Reason == "confirm_subagents" && failure.SubagentCount == 1 &&
				failure.SubagentWorktreeCount == 1 && failure.DeleteSubagents != "", failure)
			del.DeleteSubagents = failure.DeleteSubagents
			switch name {
			case "keep":
				del.KeepSubagents, del.DeleteSubagents = del.DeleteSubagents, ""
			case "both":
				del.RemoveWorktree = parent.Cwd
			case "changed":
				// A new checkout at the same path must never inherit consent.
				gitRun(t, repo, "worktree", "remove", "--force", child.Cwd)
				gitRun(t, repo, "worktree", "add", "-q", child.Cwd, branch)
				require.NoError(t, os.WriteFile(dirty, []byte("new checkout"), 0600))
				requireDeleteReason(t, e.w, del, "subagents_changed")
				for _, file := range []string{parent.File, child.File, dirty} {
					_, err := os.Stat(file)
					require.NoError(t, err)
				}
				return
			case "locked":
				gitRun(t, repo, "worktree", "lock", child.Cwd)
			}
			result := callResult[proto.SessionsDeleteResult](e.w, proto.MethodSessionsDelete, del)
			require.That(t, result.WorktreeRemoved == (name == "both") && result.SubagentWorktreesIncomplete == (name == "locked"), result)
			requireMemberDeleted(t, parent.File)
			if name == "keep" {
				e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: op.LogicalID}, nil)
			} else {
				requireMemberDeleted(t, child.File)
			}
			if name == "children" || name == "both" {
				requireMemberDeleted(t, child.Cwd)
			} else {
				_, err := os.Stat(dirty)
				require.NoError(t, err)
			}
			_, err := os.Stat(parent.Cwd)
			require.That(t, name == "both" && os.IsNotExist(err) || name != "both" && err == nil, err)
			gitRun(t, repo, "show-ref", "--verify", "refs/heads/"+branch)
		})
	}
}

func TestDeleteParentWorktreeChoice(t *testing.T) {
	for _, name := range []string{"shared", "histories", "both", "neither"} {
		t.Run(name, func(t *testing.T) {
			e := newDelegateParent(t, false, worktreeRepo(t))
			parent := e.awaitPublished(t, e.parent)
			child := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
			e.await(t, child.OperationID, "completed")
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
			e.await(t, "initial", "failed")
			del := proto.SessionsDeleteParams{LogicalID: parent.LogicalID}
			if name == "neither" {
				del.RemoveWorktree = parent.Cwd
			}
			del = confirmGroup(t, e.w, del, 1)
			keep := name == "shared" || name == "neither"
			if keep {
				del.KeepSubagents, del.DeleteSubagents = del.DeleteSubagents, ""
			}
			// The parent checkbox can change independently in the second dialog.
			del.RemoveWorktree = parent.Cwd
			if name == "neither" || name == "histories" {
				del.RemoveWorktree = ""
			}
			var result proto.SessionsDeleteResult
			e.w.call(proto.MethodSessionsDelete, del, &result)
			requireMemberDeleted(t, parent.File)
			removed := name == "both"
			require.That(t, result.WorktreeRemoved == removed, result)
			_, err := os.Stat(parent.Cwd)
			require.That(t, removed && os.IsNotExist(err) || !removed && err == nil, err)
			if keep {
				meta := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: child.LogicalID}).Session
				_, err := os.Stat(meta.Cwd)
				require.NoError(t, err)
			}
		})
	}
}

func TestDeleteParentOnly(t *testing.T) {
	e, parent, child := idleDeletionPair(t)
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{File: parent.File}, 1)
	del.KeepSubagents, del.DeleteSubagents = del.DeleteSubagents, ""
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: child.LogicalID}, nil)
	requireDeleteReason(t, e.w, del, "subagents_changed")
	_, err := os.Stat(parent.File)
	require.NoError(t, err)
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: parent.LogicalID}, nil)
	del = confirmGroup(t, e.w, proto.SessionsDeleteParams{ArchivedID: parent.LogicalID}, 1)
	del.KeepSubagents, del.DeleteSubagents = del.DeleteSubagents, ""
	e.w.call(proto.MethodSessionsDelete, del, nil)
	requireMemberDeleted(t, parent.File)
	hidden := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: true})
	require.That(t, len(hidden.Sessions) == 1 && hidden.Sessions[0].LogicalID == child.LogicalID, hidden)
	e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: child.LogicalID}, nil)
	opened := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: child.LogicalID})
	require.That(t, opened.Session.LogicalID == child.LogicalID && opened.Session.Cwd == parent.Cwd, opened)
}

func TestDeleteSubagentsMissingFile(t *testing.T) {
	e, parent, child := idleDeletionPair(t)
	e.stop()
	require.NoError(t, os.Remove(parent.File))
	restartEdge(t, &e.edgeFixture)
	scanMissingPi(t, e.w, parent.LogicalID)
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{File: parent.File}, 1)
	e.w.call(proto.MethodSessionsDelete, del, nil)
	requirePiGone(t, e.w, child.LogicalID)
	requirePiGone(t, e.w, parent.LogicalID)
}

func TestDeleteSubagents(t *testing.T) {
	e, parent, child := idleDeletionPair(t)
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, 1)
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: child.LogicalID}, nil)
	failure := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil)
	require.That(t, failure != nil && failure.Code == proto.CodeConflict && failure.Reason == "subagents_changed", failure)
	e.submitCompleted(t, e.parent, e.pi, "forkable", "second question")
	users := usersUntil(e.w, e.parent, 2, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && strings.HasPrefix(userIDs(s.Items)[1], "e")
	})
	fork := e.w.forked(e.parent, users[1])
	require.That(t, fork.ParentFile == parent.File, fork, parent)
	discoveryWait(t, e.w, func(list proto.SessionsListResult) bool {
		for _, row := range list.Sessions {
			if row.File == fork.File && row.ParentLogicalID == parent.LogicalID && row.DelegatedBy == "" {
				return true
			}
		}
		return false
	})
	del = confirmGroup(t, e.w, proto.SessionsDeleteParams{File: parent.File}, 1)
	e.w.call(proto.MethodSessionsDelete, del, nil)
	requireMemberDeleted(t, parent.File)
	visible := discoveryList(e.w).Sessions
	require.That(t, len(visible) == 1 && visible[0].File == fork.File, visible)
	hidden := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: true})
	require.That(t, len(hidden.Sessions) == 0, hidden)
	e.w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: child.LogicalID})
}

func TestDeleteSubagentsArchivedNative(t *testing.T) {
	for _, name := range []string{"confirmed", "unknown", "partial"} {
		t.Run(name, func(t *testing.T) {
			e := newDelegateControl(t, false)
			parent := e.awaitPublished(t, e.parent)
			op, h, dialog := e.start(t, "review")
			edgeAnswer(e.w, h, dialog)
			e.await(t, op.OperationID, "completed")
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
			e.await(t, "initial", "failed")
			e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: parent.LogicalID}, nil)
			del := confirmGroup(t, e.w, proto.SessionsDeleteParams{ArchivedID: parent.LogicalID}, 1)
			switch name {
			case "partial":
				// Switch the parent's physical identity after group preflight.
				gate := filepath.Join(e.cxHome, "hold-delete")
				writeJSON(t, gate, true)
				request := e.w.send(proto.MethodSessionsDelete, del)
				waitFor(t, 3*time.Second, "child delete in flight", func() bool { return e.cxCount(t, "thread/delete") == 1 })
				data, err := os.ReadFile(parent.File)
				require.NoError(t, err)
				require.NoError(t, os.Rename(parent.File, parent.File+".old"))
				require.NoError(t, os.WriteFile(parent.File, data, 0600))
				require.NoError(t, os.Remove(gate))
				failure := e.w.wait(request, nil)
				require.That(t, failure != nil && failure.Reason == "delete_partial", failure)
				_, err = os.Stat(parent.File)
				require.NoError(t, err)
				e.w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: op.LogicalID})
				e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: parent.LogicalID}, nil)
			case "unknown":
				writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"dropDeleteReply": true})
				requireDeleteReason(t, e.w, del, "delete_unknown")
				e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: parent.LogicalID}, nil)
				require.That(t, len(discoveryList(e.w).Sessions) == 2)
			default:
				e.w.call(proto.MethodSessionsDelete, del, nil)
				requireMemberDeleted(t, parent.File)
				require.That(t, len(discoveryList(e.w).Sessions) == 0)
			}
			require.That(t, e.cxCount(t, "thread/delete") == 1)
		})
	}
}

func TestDeleteSubagentsCodexRevision(t *testing.T) {
	for _, field := range []string{"sessionId", "updatedAt"} {
		t.Run(field, func(t *testing.T) {
			e := newDelegateControl(t, false)
			parent := e.awaitPublished(t, e.parent)
			var last proto.SessionMeta
			for _, name := range []string{"one", "two"} {
				op, h, dialog := e.start(t, name)
				edgeAnswer(e.w, h, dialog)
				e.await(t, op.OperationID, "completed")
				if child := e.awaitPublished(t, h); child.LogicalID > last.LogicalID {
					last = child
				}
			}
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
			e.await(t, "initial", "failed")
			del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, 2)

			// Children commit in ID order. Change only the second thread after
			// both passed preflight, while the first deletion is in flight.
			gate := filepath.Join(e.cxHome, "hold-delete")
			writeJSON(t, gate, true)
			t.Cleanup(func() { _ = os.Remove(gate) })
			request := e.w.send(proto.MethodSessionsDelete, del)
			waitFor(t, 3*time.Second, "first child delete", func() bool { return e.cxCount(t, "thread/delete") == 1 })
			file := filepath.Join(e.cxHome, "fixture-threads", last.NativeID+".json")
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			var thread map[string]any
			require.NoError(t, json.Unmarshal(data, &thread))
			if field == "sessionId" {
				thread[field] = "6c55d92b-c8a9-4e17-8000-0123456789ac"
			} else {
				thread[field] = thread[field].(float64) + 1
			}
			writeJSON(t, file, thread)
			require.NoError(t, os.Remove(gate))
			failure := e.w.wait(request, nil)
			require.That(t, e.cxCount(t, "thread/delete") == 1, "deleted changed thread", failure)
			require.That(t, failure != nil && failure.Reason == "delete_partial", failure)
			_, err = os.Stat(file)
			require.NoError(t, err)
			_, err = os.Stat(parent.File)
			require.NoError(t, err)
		})
	}
}

func TestDeleteSubagentsStaleEmpty(t *testing.T) {
	e, parent, child := idleDeletionPair(t)
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, 1)
	e.w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: child.LogicalID}, nil)
	failure := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil)
	require.That(t, failure != nil && failure.Code == proto.CodeConflict && failure.Reason == "subagents_changed", failure)
	require.That(t, len(discoveryList(e.w).Sessions) == 1)
	e.w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, nil)
}

func TestDeleteSubagentsBusy(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent)
	first := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Idle", "prompt": "done"})
	e.await(t, first.OperationID, "completed")
	e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Busy", "prompt": "/controller-hold"})
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, 2)
	failure := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil)
	require.That(t, failure != nil && failure.Reason == "writer_busy", failure)
	require.That(t, len(discoveryList(e.w).Sessions) == 3)
}

func TestDeletePreviewNoChildren(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent)
	// Also create a Codex child so we can verify DeleteAll validation on a leaf session.
	op, h, dialog := e.start(t, "review")
	edgeAnswer(e.w, h, dialog)
	e.await(t, op.OperationID, "completed")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")

	var childRow proto.SessionSummary
	for _, row := range discoveryList(e.w).Sessions {
		if row.LogicalID == op.LogicalID {
			childRow = row
		}
	}
	require.That(t, childRow.LogicalID != "" && childRow.DeleteAll != "", childRow)

	// Leaf Codex session: DeleteAll is validated, no native deletion occurs, empty preview returned.
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{LogicalID: childRow.LogicalID})
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{LogicalID: childRow.LogicalID, DeleteAll: "stale"})
	var raw json.RawMessage
	e.w.call(proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{LogicalID: childRow.LogicalID, DeleteAll: childRow.DeleteAll}, &raw)
	require.That(t, string(raw) == "{}", string(raw))
	require.That(t, e.cxCount(t, "thread/delete") == 0)

	// Delete the child so parent now has zero direct subagents.
	e.w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: childRow.LogicalID, DeleteAll: childRow.DeleteAll}, nil)
	require.That(t, e.cxCount(t, "thread/delete") == 1)

	for _, params := range []proto.SessionsDeleteParams{
		{LogicalID: parent.LogicalID},
		{File: parent.File},
	} {
		raw = nil
		e.w.call(proto.MethodSessionsDeletePreview, params, &raw)
		require.That(t, string(raw) == "{}", string(raw))
		_, err := os.Stat(parent.File)
		require.NoError(t, err)
		require.That(t, len(discoveryList(e.w).Sessions) == 1)
	}

	// Archived selector on visible session must refuse without mutating.
	failure := e.w.wait(e.w.send(proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{ArchivedID: parent.LogicalID}), nil)
	require.That(t, failure != nil && failure.Code == proto.CodeUnavailable && failure.Reason == "delete_changed", failure)

	// Hide parent, then preview via ArchivedID: empty result and still present.
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: parent.LogicalID}, nil)
	raw = nil
	e.w.call(proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{ArchivedID: parent.LogicalID}, &raw)
	require.That(t, string(raw) == "{}", string(raw))
	_, err := os.Stat(parent.File)
	require.NoError(t, err)
	hidden := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: true})
	require.That(t, len(hidden.Sessions) == 1 && hidden.Sessions[0].LogicalID == parent.LogicalID, hidden)

	// Invalid selector combinations match sessions.delete validation.
	e.w.fails(proto.CodeBadRequest, proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{ArchivedID: parent.LogicalID, LogicalID: parent.LogicalID})
	e.w.fails(proto.CodeBadRequest, proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{DeleteAll: "tok", File: parent.File})
}

func TestDeletePreviewSelectorsAndToken(t *testing.T) {
	for _, selector := range []string{"logical", "file", "archived", "keep", "worktree", "missing_file"} {
		t.Run(selector, func(t *testing.T) {
			var (
				e      delegateControl
				parent proto.SessionMeta
				child  proto.OperationStatus
				childM proto.SessionInfo
			)
			if selector == "worktree" {
				repo := worktreeRepo(t)
				e = newDelegateParent(t, false, repo)
				parent = e.awaitPublished(t, e.parent)
				child = e.dispatch(t, "create_subagent", map[string]any{"profile": "worker", "title": "Worker", "prompt": "done", "worktree": true})
				e.await(t, child.OperationID, "completed")
				childM = callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: child.LogicalID}).Session
				e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
				e.await(t, "initial", "failed")
			} else {
				e, parent, child = idleDeletionPair(t)
			}

			var params proto.SessionsDeleteParams
			switch selector {
			case "logical", "keep", "worktree":
				params = proto.SessionsDeleteParams{LogicalID: parent.LogicalID}
			case "file":
				params = proto.SessionsDeleteParams{File: parent.File}
			case "archived":
				e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: parent.LogicalID}, nil)
				params = proto.SessionsDeleteParams{ArchivedID: parent.LogicalID}
			case "missing_file":
				e.stop()
				require.NoError(t, os.Remove(parent.File))
				restartEdge(t, &e.edgeFixture)
				scanMissingPi(t, e.w, parent.LogicalID)
				params = proto.SessionsDeleteParams{File: parent.File}
			}

			preview := callResult[proto.SessionsDeletePreviewResult](e.w, proto.MethodSessionsDeletePreview, params)
			wantTrees := 0
			if selector == "worktree" {
				wantTrees = 1
			}
			require.That(t, preview.SubagentCount == 1 && preview.SubagentWorktreeCount == wantTrees && preview.DeleteSubagents != "", preview)

			// Verify preview was strictly read-only: nothing deleted on disk or in catalog.
			if selector != "missing_file" {
				_, err := os.Stat(parent.File)
				require.NoError(t, err)
			}
			if selector == "worktree" {
				_, err := os.Stat(childM.File)
				require.NoError(t, err)
				_, err = os.Stat(childM.Cwd)
				require.NoError(t, err)
			}
			if selector == "archived" {
				hidden := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: true})
				require.That(t, len(hidden.Sessions) == 1 && hidden.Sessions[0].LogicalID == parent.LogicalID, hidden)
				require.That(t, len(discoveryList(e.w).Sessions) == 1)
			} else {
				require.That(t, len(discoveryList(e.w).Sessions) == 2)
			}

			// The preview token must be directly accepted by sessions.delete.
			del := params
			if selector == "keep" {
				del.KeepSubagents = preview.DeleteSubagents
			} else {
				del.DeleteSubagents = preview.DeleteSubagents
			}
			e.w.call(proto.MethodSessionsDelete, del, nil)

			if selector == "keep" {
				requireMemberDeleted(t, parent.File)
				remaining := discoveryList(e.w).Sessions
				require.That(t, len(remaining) == 1 && remaining[0].LogicalID == child.LogicalID, remaining)
			} else {
				if selector != "missing_file" {
					requireMemberDeleted(t, parent.File)
				}
				if selector == "worktree" {
					requireMemberDeleted(t, childM.File)
					requireMemberDeleted(t, childM.Cwd)
				}
				requirePiGone(t, e.w, child.LogicalID)
				requirePiGone(t, e.w, parent.LogicalID)
			}
		})
	}
}

func TestDeletePreviewEmptyThenChildAddedConflicts(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent)

	// Preview while parent is active and has zero children: succeeds read-only.
	preview := callResult[proto.SessionsDeletePreviewResult](e.w, proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{LogicalID: parent.LogicalID})
	require.That(t, preview == (proto.SessionsDeletePreviewResult{}), preview)

	// A child is added after the empty preview.
	child := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
	e.await(t, child.OperationID, "completed")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")

	// Normal sessions.delete without a subagent token must safely refuse with confirm_subagents.
	failure := e.w.wait(e.w.send(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}), nil)
	require.That(t, failure != nil && failure.Code == proto.CodeConflict && failure.Reason == "confirm_subagents" &&
		failure.SubagentCount == 1 && failure.DeleteSubagents != "", failure)
	_, err := os.Stat(parent.File)
	require.NoError(t, err)
	require.That(t, len(discoveryList(e.w).Sessions) == 2)
}
