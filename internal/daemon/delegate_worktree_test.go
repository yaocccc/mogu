//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func assertSafeWorktreeError(t *testing.T, msg string, forbidden ...string) {
	t.Helper()
	for _, s := range forbidden {
		if s != "" {
			require.Thatf(t, !strings.Contains(msg, s), "error leaked %q: %s", s, msg)
		}
	}
}

func agentBranches(t *testing.T, repo string) []string {
	t.Helper()
	var out []string
	for line := range strings.SplitSeq(gitRun(t, repo, "branch", "--list", "agent-*"), "\n") {
		if name := strings.TrimSpace(strings.TrimLeft(line, "*+ ")); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func TestDelegateWorktreeCleanupPendingPreflight(t *testing.T) {
	e := newDelegateControl(t, true)
	repo := filepath.Join(e.root, "repo")
	release := daemon.HoldWriterCleanup(t, e.s, "cx")

	res := e.tool(t, "create_subagent", map[string]any{
		"profile":  "review",
		"title":    "Blocked",
		"prompt":   "review",
		"worktree": true,
	}, true)
	msg := res.Content[0].(*sdk.TextContent).Text
	require.That(t, msg == "cleanup_pending", msg)
	assertSafeWorktreeError(t, msg, e.root, e.cfg.StateDir, "worktrees", "cx", "codex", "manual cleanup")

	list := e.tool(t, "list_subagents", map[string]string{}, false)
	require.That(t, stringify(list.StructuredContent) == `{"subagents":[]}`, list.StructuredContent)
	require.That(t, e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0)

	worktrees := gitRun(t, repo, "worktree", "list", "--porcelain")
	require.That(t, strings.Count(worktrees, "worktree ") == 1 && len(agentBranches(t, repo)) == 0, "cleanup_pending left an orphaned checkout", worktrees)

	// Releasing the cleanup fence allows the worktree subagent to start normally.
	release()
	ok := e.dispatch(t, "create_subagent", map[string]any{
		"profile":  "review",
		"title":    "Unblocked",
		"prompt":   "review",
		"worktree": true,
	})
	child := coldEdge(t, e.edgeFixture, ok.LogicalID)
	require.That(t, child.Cwd != repo && child.ProjectCwd == repo, child.SessionInfo)
	worktrees = gitRun(t, repo, "worktree", "list", "--porcelain")
	require.That(t, strings.Count(worktrees, "worktree ") == 2 && len(agentBranches(t, repo)) == 1, worktrees)
}

func TestDelegateWorktreeDisabledToolsPreflight(t *testing.T) {
	e := newDelegateControl(t, true)
	repo := filepath.Join(e.root, "repo")
	require.NoError(t, os.WriteFile(filepath.Join(e.cfg.StateDir, "backend-tools.json"), []byte("{not-json"), 0o600))

	res := e.tool(t, "create_subagent", map[string]any{
		"profile":  "review",
		"title":    "CorruptTools",
		"prompt":   "review",
		"worktree": true,
	}, true)
	msg := res.Content[0].(*sdk.TextContent).Text
	assertSafeWorktreeError(t, msg, e.root, e.cfg.StateDir, "backend-tools.json", "cx", "codex", "manual cleanup")

	list := e.tool(t, "list_subagents", map[string]string{}, false)
	require.That(t, stringify(list.StructuredContent) == `{"subagents":[]}`, list.StructuredContent)
	require.That(t, e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0)
	worktrees := gitRun(t, repo, "worktree", "list", "--porcelain")
	require.That(t, strings.Count(worktrees, "worktree ") == 1 && len(agentBranches(t, repo)) == 0, worktrees)
}

func TestDelegateWorktreeStaleProjectPreflight(t *testing.T) {
	project := worktreeRepo(t)
	e := newDelegateParent(t, false, project)
	linked := filepath.Join(e.root, "linked")
	gitRun(t, project, "worktree", "remove", linked)
	gitRun(t, e.root, "init", "-q", "-b", "independent", linked)
	gitRun(t, linked, "commit", "--allow-empty", "-qm", "independent")

	res := e.tool(t, "create_subagent", map[string]any{
		"profile":  "review",
		"title":    "StaleParent",
		"prompt":   "review",
		"worktree": true,
	}, true)
	msg := res.Content[0].(*sdk.TextContent).Text
	assertSafeWorktreeError(t, msg, e.root, project, linked, "worktrees", "cx", "codex", "manual cleanup")

	list := e.tool(t, "list_subagents", map[string]string{}, false)
	require.That(t, stringify(list.StructuredContent) == `{"subagents":[]}`, list.StructuredContent)
	require.That(t, e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0)
	for _, repo := range []string{project, linked} {
		worktrees := gitRun(t, repo, "worktree", "list", "--porcelain")
		require.That(t, strings.Count(worktrees, "worktree ") == 1 && len(agentBranches(t, repo)) == 0, repo, worktrees)
	}
}

func TestDelegateWorktreePostCreateFailureHint(t *testing.T) {
	e := newDelegateControl(t, true)
	repo := filepath.Join(e.root, "repo")
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"unavailable": []string{"thread/start"}})

	res := e.tool(t, "create_subagent", map[string]any{
		"profile":  "review",
		"title":    "OpenFail",
		"prompt":   "review",
		"worktree": true,
	}, true)
	msg := res.Content[0].(*sdk.TextContent).Text
	branches := agentBranches(t, repo)
	require.That(t, len(branches) == 1, "worktree branch should remain for manual cleanup", branches)
	worktrees := gitRun(t, repo, "worktree", "list", "--porcelain")
	require.That(t, strings.Count(worktrees, "worktree ") == 2, "worktree should not be auto-deleted", worktrees)
	_, err := os.Stat(filepath.Join(e.cfg.StateDir, "worktrees", branches[0]))
	require.NoError(t, err)

	require.That(t, strings.Contains(msg, "creation_unconfirmed"), msg)
	require.That(t, strings.Contains(msg, "Git worktree and branch were created and kept for manual cleanup"), msg)
	require.That(t, strings.Contains(msg, "do not resend"), msg)
	assertSafeWorktreeError(t, msg, e.root, e.cfg.StateDir, repo, "worktrees", branches[0], "cx", "codex")
	require.That(t, e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0)
}

func TestDelegateWorktreeFinalCheckRace(t *testing.T) {
	e := newDelegateControl(t, true)
	repo := filepath.Join(e.root, "repo")

	bin := t.TempDir()
	realGit, err := exec.LookPath("git")
	require.NoError(t, err)
	t.Setenv("REAL_GIT", realGit)
	t.Setenv("BARRIER", bin)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(`#!/bin/sh
"$REAL_GIT" "$@"
status=$?
case "$*" in *"worktree add"*)
  if [ "$status" -eq 0 ]; then
    touch "$BARRIER/added"
    while [ ! -e "$BARRIER/go" ]; do sleep 0.01; done
  fi;;
esac
exit "$status"
`), 0o700))

	done := make(chan askResult, 1)
	go func() {
		res, callErr := e.client.CallTool(t.Context(), &sdk.CallToolParams{
			Name: "create_subagent",
			Arguments: map[string]any{
				"profile":  "review",
				"title":    "Raced",
				"prompt":   "review",
				"worktree": true,
			},
		})
		done <- askResult{res, callErr}
	}()
	waitFor(t, 5*time.Second, "git worktree add completion", func() bool {
		_, err := os.Stat(filepath.Join(bin, "added"))
		return err == nil
	})
	// Install the cleanup fence only after preflight and git worktree add succeeded.
	daemon.HoldWriterCleanup(t, e.s, "cx")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "go"), nil, 0o600))

	got := waitAsk(t, done)
	require.NoError(t, got.err)
	require.That(t, got.result.IsError, got.result.Content)
	msg := got.result.Content[0].(*sdk.TextContent).Text
	branches := agentBranches(t, repo)
	require.That(t, len(branches) == 1, branches)
	worktrees := gitRun(t, repo, "worktree", "list", "--porcelain")
	require.That(t, strings.Count(worktrees, "worktree ") == 2, worktrees)

	require.That(t, strings.Contains(msg, "cleanup_pending"), msg)
	require.That(t, strings.Contains(msg, "Git worktree and branch were created and kept for manual cleanup"), msg)
	require.That(t, strings.Contains(msg, "do not resend"), msg)
	assertSafeWorktreeError(t, msg, e.root, e.cfg.StateDir, repo, "worktrees", branches[0], "cx", "codex")

	list := e.tool(t, "list_subagents", map[string]string{}, false)
	require.That(t, stringify(list.StructuredContent) == `{"subagents":[]}`, list.StructuredContent)
	require.That(t, e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0)
}

func TestDelegateWorktreeSubmitReceiptFailureHint(t *testing.T) {
	e := newDelegateControl(t, true)
	repo := filepath.Join(e.root, "repo")
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true})
	daemon.InstallReviewFault(e.s, "", "accepted")

	res := e.tool(t, "create_subagent", map[string]any{
		"profile":  "review",
		"title":    "ReceiptFail",
		"prompt":   "review",
		"worktree": true,
	}, true)
	msg := res.Content[0].(*sdk.TextContent).Text
	branches := agentBranches(t, repo)
	require.That(t, len(branches) == 1, branches)
	worktrees := gitRun(t, repo, "worktree", "list", "--porcelain")
	require.That(t, strings.Count(worktrees, "worktree ") == 2, worktrees)

	require.That(t, strings.Contains(msg, "reconciliation_required"), msg)
	require.That(t, strings.Contains(msg, "Git worktree and branch were created and kept for manual cleanup"), msg)
	require.That(t, strings.Contains(msg, "logicalId=") && strings.Contains(msg, "operationId="), msg)
	require.That(t, strings.Contains(msg, "do not resend"), msg)
	assertSafeWorktreeError(t, msg, e.root, e.cfg.StateDir, repo, "worktrees", branches[0], "cx", "codex")

	// Extract operationId and confirm the session settles without any resend or cleanup.
	_, after, ok := strings.Cut(msg, "operationId=")
	require.That(t, ok, msg)
	opID, _, _ := strings.Cut(after, " ")
	op := e.await(t, opID, "accepted")
	require.That(t, op.LogicalID != "" && e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1, op)

	var list struct {
		Subagents []struct{ LogicalID, Cwd string }
	}
	listed := e.tool(t, "list_subagents", map[string]string{}, false)
	require.NoError(t, json.Unmarshal([]byte(stringify(listed.StructuredContent)), &list))
	require.That(t, len(list.Subagents) == 1 && list.Subagents[0].LogicalID == op.LogicalID && filepath.Base(list.Subagents[0].Cwd) == branches[0], list)
}

func TestDelegateWorktreeRejectedFirstInput(t *testing.T) {
	e := newDelegateControl(t, true)
	parent := e.awaitPublished(t, e.parent).LogicalID
	repo := filepath.Join(e.root, "repo")
	res := e.tool(t, "create_subagent", map[string]any{
		"profile": "worker", "title": "Rejected", "prompt": "/reject-prompt", "worktree": true,
	}, false)
	var result struct {
		proto.OperationStatus
		WorktreeNotice string
	}
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &result))
	require.That(t, result.State == "failed" && result.NotDelivered && result.OperationStatus == e.op(result.OperationID), result)
	msg := res.Content[0].(*sdk.TextContent).Text
	require.That(t, strings.Contains(msg, `"action":"dispatch"`), msg)
	branches := agentBranches(t, repo)
	require.That(t, len(branches) == 1 && commands(t, e.root, "prompt") == 2, branches)
	assertSafeWorktreeError(t, msg, e.root, repo, branches[0])
	// On restart the rejected, empty draft is no longer a child. Its receipt
	// must warn about the checkout even when the tool itself did not fail.
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")
	e.stop()
	restartEdge(t, &e.edgeFixture)
	preview := callResult[proto.SessionsDeletePreviewResult](e.w, proto.MethodSessionsDeletePreview, proto.SessionsDeleteParams{LogicalID: parent})
	require.That(t, preview.SubagentCount == 0 && preview.SubagentWorktreeCount == 0, preview)
	require.That(t, strings.Count(gitRun(t, repo, "worktree", "list", "--porcelain"), "worktree ") == 2)
	require.That(t, strings.Contains(result.WorktreeNotice, "Git worktree and branch were created and kept") && strings.Contains(msg, result.WorktreeNotice), msg)
}

func TestDelegateWorktreePendingFirstInput(t *testing.T) {
	repo := worktreeRepo(t)
	e := newAgyDelegate(t, repo)
	gate := filepath.Join(e.root, "reject")
	res := e.tool(t, "create_subagent", map[string]any{
		"profile": "stream", "title": "Pending", "prompt": "reject-pre:" + gate, "worktree": true,
	}, false)
	var result struct {
		proto.OperationStatus
		WorktreeNotice string
	}
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &result))
	require.That(t, result.State == "send_attempting" && result.OperationStatus == e.op(result.OperationID), result)
	writeJSON(t, gate, true)
	failed := e.await(t, result.OperationID, "failed")
	require.That(t, failed.NotDelivered && len(agentBranches(t, repo)) == 1, failed)
	require.That(t, strings.Contains(result.WorktreeNotice, "worktree and branch") && strings.Contains(result.WorktreeNotice, "do not resend"), result)
	assertSafeWorktreeError(t, result.WorktreeNotice, e.root, repo)
}

func TestDelegateWorktreeUnknownDeliveryPreserved(t *testing.T) {
	e := newDelegateControl(t, true)
	repo := filepath.Join(e.root, "repo")
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"lostTurnAck": true, "processLocalRun": true, "expectStart": "first"})

	res := e.tool(t, "create_subagent", map[string]any{
		"profile":  "retry",
		"title":    "UnknownSubmit",
		"prompt":   "first",
		"worktree": true,
	}, false)
	var op proto.OperationStatus
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &op))
	require.That(t, op.State == "unknown" && !op.NotDelivered && op.LogicalID != "" && op == e.op(op.OperationID), op)
	e.checkReceipt(t, op, "dispatch")
	msg := res.Content[0].(*sdk.TextContent).Text
	require.That(t, strings.Contains(msg, "worktreeNotice") && strings.Contains(msg, "do not resend"), msg)
	branches := agentBranches(t, repo)
	require.That(t, len(branches) == 1, branches)
	worktrees := gitRun(t, repo, "worktree", "list", "--porcelain")
	require.That(t, strings.Count(worktrees, "worktree ") == 2, worktrees)
	require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "startAttempt") == 1)
}

func TestDelegateWorktreeGitAddFailureHint(t *testing.T) {
	e := newDelegateControl(t, true)
	repo := filepath.Join(e.root, "repo")

	bin := t.TempDir()
	realGit, err := exec.LookPath("git")
	require.NoError(t, err)
	t.Setenv("REAL_GIT", realGit)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(`#!/bin/sh
case "$*" in *"worktree add"*)
  echo "simulated private git failure: /secret/path" >&2
  exit 1;;
esac
exec "$REAL_GIT" "$@"
`), 0o700))

	res := e.tool(t, "create_subagent", map[string]any{
		"profile":  "review",
		"title":    "GitAddFail",
		"prompt":   "review",
		"worktree": true,
	}, true)
	msg := res.Content[0].(*sdk.TextContent).Text
	require.That(t, strings.Contains(msg, "worktree_create_failed"), msg)
	require.That(t, strings.Contains(msg, "inspect and remove manually"), msg)
	assertSafeWorktreeError(t, msg, e.root, e.cfg.StateDir, repo, "/secret/path", "simulated private", "worktrees", "cx", "codex")

	// Prepared directory must not be auto-deleted; no subagent or native session started.
	entries, err := os.ReadDir(filepath.Join(e.cfg.StateDir, "worktrees"))
	require.NoError(t, err)
	require.That(t, len(entries) == 1 && strings.HasPrefix(entries[0].Name(), "agent-"), entries)
	assertSafeWorktreeError(t, msg, entries[0].Name())
	list := e.tool(t, "list_subagents", map[string]string{}, false)
	require.That(t, stringify(list.StructuredContent) == `{"subagents":[]}`, list.StructuredContent)
	require.That(t, e.cxCount(t, "create") == 0 && e.cxCount(t, "turn/start") == 0)
}
