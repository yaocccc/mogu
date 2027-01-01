//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func confirmGroup(t *testing.T, w *wire, params proto.SessionsDeleteParams, count int) proto.SessionsDeleteParams {
	t.Helper()
	preview := callResult[proto.SessionsDeletePreviewResult](w, proto.MethodSessionsDeletePreview, params)
	require.That(t, preview.SubagentCount == count && preview.DeleteSubagents != "", preview)
	params.DeleteSubagents = preview.DeleteSubagents
	return params
}

// A dispatch and even the index commit can precede publication by the
// live handle. Wait for its identity, not for the worker to become idle.
func (e delegateControl) publishedWorker(t *testing.T, args any) proto.OperationStatus {
	t.Helper()
	op := e.dispatch(t, "create_subagent", args)
	waitFor(t, 5*time.Second, "published child "+op.LogicalID, func() bool {
		return slices.ContainsFunc(liveList(e.w), func(row proto.SessionInfo) bool {
			return row.LogicalID == op.LogicalID && row.Source != "" && row.NativeID != ""
		})
	})
	return op
}

func idleDeletionPair(t *testing.T) (delegateControl, proto.SessionMeta, proto.OperationStatus) {
	t.Helper()
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent)
	child := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
	e.await(t, child.OperationID, "completed")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")
	return e, parent, child
}

func TestDeleteDelegatedSessionKeepsWorktree(t *testing.T) {
	e := newDelegateParent(t, false, worktreeRepo(t))
	parent := e.awaitPublished(t, e.parent)
	child := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
	e.await(t, child.OperationID, "completed")
	meta := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: child.LogicalID}).Session
	require.That(t, meta.Cwd == parent.Cwd && meta.ProjectCwd == parent.ProjectCwd && meta.Cwd != meta.ProjectCwd, meta)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")
	// Deleting the child alone cannot remove the shared checkout.
	dirty := filepath.Join(meta.Cwd, "untracked")
	require.NoError(t, os.WriteFile(dirty, []byte("local"), 0600))
	result := callResult[proto.SessionsDeleteResult](e.w, proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: child.LogicalID, RemoveWorktree: meta.Cwd})
	require.That(t, !result.WorktreeRemoved, result)
	requireMemberDeleted(t, meta.File)
	_, err := os.Stat(dirty)
	require.NoError(t, err)
}

func TestDeleteSubagentWorktrees(t *testing.T) {
	for _, name := range []string{"children", "both", "changed", "locked"} {
		t.Run(name, func(t *testing.T) {
			repo := worktreeRepo(t)
			e := newDelegateParent(t, false, repo)
			parent := e.awaitPublished(t, e.parent)
			op := e.publishedWorker(t, map[string]any{"profile": "worker", "title": "Worker", "prompt": "done", "worktree": true})
			e.await(t, op.OperationID, "completed")
			child := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: op.LogicalID}).Session
			require.That(t, child.ProjectCwd == repo && child.Cwd != parent.Cwd && child.Cwd != repo, child)
			other := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Shared", "prompt": "done"})
			e.await(t, other.OperationID, "completed")
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
			e.await(t, "initial", "failed")
			e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: op.LogicalID}, nil)
			dirty := filepath.Join(child.Cwd, "untracked")
			require.NoError(t, os.WriteFile(dirty, []byte("local"), 0600))
			branch := strings.TrimSpace(gitRun(t, child.Cwd, "branch", "--show-current"))
			del := proto.SessionsDeleteParams{LogicalID: parent.LogicalID}
			e.stop()
			restartEdge(t, &e.edgeFixture)
			preview := callResult[proto.SessionsDeletePreviewResult](e.w, proto.MethodSessionsDeletePreview, del)
			require.That(t, preview.SubagentCount == 2 && preview.SubagentWorktreeCount == 1 && preview.DeleteSubagents != "", preview)
			del.DeleteSubagents = preview.DeleteSubagents
			switch name {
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
			requireMemberDeleted(t, child.File)
			requirePiGone(t, e.w, other.LogicalID)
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
	for _, name := range []string{"histories", "both"} {
		t.Run(name, func(t *testing.T) {
			e := newDelegateParent(t, false, worktreeRepo(t))
			parent := e.awaitPublished(t, e.parent)
			child := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
			e.await(t, child.OperationID, "completed")
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
			e.await(t, "initial", "failed")
			del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, 1)
			if name == "both" {
				del.RemoveWorktree = parent.Cwd
			}
			var result proto.SessionsDeleteResult
			e.w.call(proto.MethodSessionsDelete, del, &result)
			requireMemberDeleted(t, parent.File)
			removed := name == "both"
			require.That(t, result.WorktreeRemoved == removed, result)
			_, err := os.Stat(parent.Cwd)
			require.That(t, removed && os.IsNotExist(err) || !removed && err == nil, err)
			requirePiGone(t, e.w, child.LogicalID)
		})
	}
}

func TestDeleteParentRequiresGroupConsent(t *testing.T) {
	e, parent, child := idleDeletionPair(t)
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, 1)
	// Even if an obsolete request reaches the new decoder, an ignored field
	// cannot count as consent to delete the group.
	old := map[string]string{"logicalId": parent.LogicalID, "keepSubagents": del.DeleteSubagents}
	e.w.fails(proto.CodeConflict, proto.MethodSessionsDelete, old)
	_, err := os.Stat(parent.File)
	require.NoError(t, err)
	requireChildren(t, e.w, parent.LogicalID, child.LogicalID)
}

func requireChildren(t *testing.T, w *wire, parent string, ids ...string) {
	t.Helper()
	list := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{DelegatedBy: parent})
	require.That(t, len(list.Sessions) == len(ids), list)
	for _, id := range ids {
		require.That(t, slices.ContainsFunc(list.Sessions, func(r proto.SessionSummary) bool { return r.LogicalID == id }), id, list)
	}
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
				require.That(t, len(discoveryList(e.w).Sessions) == 1)
				requireChildren(t, e.w, parent.LogicalID, op.LogicalID)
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

func TestDeleteSubagentsReconcilesOnlyConfirmedGroup(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent)
	child := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Worker", "prompt": "/controller-hold"})
	e.stop()
	restartEdge(t, &e.edgeFixture)

	params := proto.SessionsDeleteParams{File: parent.File}
	del := confirmGroup(t, e.w, params, 1)
	requireDeleteReason(t, e.w, params, "subagents_changed")
	for _, id := range []string{"initial", child.OperationID} {
		op := e.op(id)
		require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
	}
	// The child passes preflight first. A damaged parent must prevent all
	// removals without undoing the child's verified receipt.
	children := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{DelegatedBy: parent.LogicalID})
	require.That(t, len(children.Sessions) == 1 && children.Sessions[0].LogicalID == child.LogicalID, children)
	original, err := os.Stat(parent.File)
	require.NoError(t, err)
	appendNativeFixture(t, parent.File, `{"type":"message"`)
	requireDeleteReason(t, e.w, del, "native_mutation_unavailable")
	for _, file := range []string{parent.File, children.Sessions[0].File} {
		_, err := os.Stat(file)
		require.NoError(t, err)
	}
	settled, pending := e.op(child.OperationID), e.op("initial")
	require.That(t, settled.State == "failed" && settled.Reason == "interrupted", settled)
	require.That(t, pending.State == "accepted" && pending.Reason == "terminal_unknown", pending)

	require.NoError(t, os.Truncate(parent.File, original.Size()))
	del = confirmGroup(t, e.w, params, 1)
	e.w.call(proto.MethodSessionsDelete, del, nil)
	parentOp := e.op("initial")
	require.That(t, parentOp.State == "failed" && parentOp.Reason == "interrupted" && e.op(child.OperationID) == settled, parentOp)
	requirePiGone(t, e.w, child.LogicalID)
	requirePiGone(t, e.w, parent.LogicalID)
	e.requirePiInputs(t, "/fixture-hold", "/controller-hold")
}

func TestDeleteSubagentsRejectedParentKeepsIdleChild(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent)
	child := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
	e.await(t, child.OperationID, "completed")
	e.stop()
	appendNativeFixture(t, parent.File, `{"type":"message"`)
	restartEdge(t, &e.edgeFixture)

	h := coldEdge(t, e.edgeFixture, child.LogicalID)
	e.submitCompleted(t, h.Session, e.pi, "child-local", "after restart")
	waitChildIdle(t, e.w, h.Session, child.LogicalID)
	pid, inputs := e.piCalls(t)
	pending := e.op("initial")
	require.That(t, pending.State == "accepted" && pending.Reason == "terminal_unknown", pending)

	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{File: parent.File}, 1)
	requireDeleteReason(t, e.w, del, "native_mutation_unavailable")
	m := e.w.snapshot(h.Session).Meta
	require.That(t, m.Phase == proto.PhaseLive && !m.Busy && pid > 0 && alive(pid), m.Phase, pid)
	require.That(t, e.op("initial") == pending, "parent receipt changed")
	e.requirePiInputs(t, inputs...)
}

func TestDeleteSubagentsBusy(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent)
	first := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Idle", "prompt": "done"})
	e.await(t, first.OperationID, "completed")
	second := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Busy", "prompt": "/controller-hold"})
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, 2)
	failure := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil)
	require.That(t, failure != nil && failure.Reason == "writer_busy", failure)
	require.That(t, len(discoveryList(e.w).Sessions) == 1)
	requireChildren(t, e.w, parent.LogicalID, first.LogicalID, second.LogicalID)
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

	page := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{DelegatedBy: parent.LogicalID})
	require.That(t, len(page.Sessions) == 1, page)
	childRow := page.Sessions[0]
	require.That(t, childRow.LogicalID == op.LogicalID && childRow.DeleteAll != "", childRow)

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
	for _, selector := range []string{"logical", "file", "archived", "worktree", "missing_file"} {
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
				child = e.publishedWorker(t, map[string]any{"profile": "worker", "title": "Worker", "prompt": "done", "worktree": true})
				e.await(t, child.OperationID, "completed")
				childM = callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: child.LogicalID}).Session
				e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
				e.await(t, "initial", "failed")
			} else {
				e, parent, child = idleDeletionPair(t)
			}

			var params proto.SessionsDeleteParams
			switch selector {
			case "logical", "worktree":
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
				require.That(t, len(discoveryList(e.w).Sessions) == 0)
			} else {
				require.That(t, len(discoveryList(e.w).Sessions) == 1)
			}
			requireChildren(t, e.w, parent.LogicalID, child.LogicalID)

			// The preview token must be directly accepted by sessions.delete.
			params.DeleteSubagents = preview.DeleteSubagents
			e.w.call(proto.MethodSessionsDelete, params, nil)
			if selector != "missing_file" {
				requireMemberDeleted(t, parent.File)
			}
			if selector == "worktree" {
				requireMemberDeleted(t, childM.File)
				requireMemberDeleted(t, childM.Cwd)
			}
			requirePiGone(t, e.w, child.LogicalID)
			requirePiGone(t, e.w, parent.LogicalID)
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
	child := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Worker", "prompt": "done"})
	e.await(t, child.OperationID, "completed")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")

	requireDeleteReason(t, e.w, proto.SessionsDeleteParams{LogicalID: parent.LogicalID}, "subagents_changed")
	_, err := os.Stat(parent.File)
	require.NoError(t, err)
	requireChildren(t, e.w, parent.LogicalID, child.LogicalID)
}
