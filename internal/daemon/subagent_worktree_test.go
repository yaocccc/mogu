package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func agentCheckout(t *testing.T) (*Server, catalog.Logical, catalog.Logical) {
	t.Helper()
	return agentCheckoutWithParent(t, false)
}

func agentCheckoutWithParent(t *testing.T, linked bool) (*Server, catalog.Logical, catalog.Logical) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo, state := filepath.Join(base, "repo"), filepath.Join(base, "state")
	require.NoError(t, os.Mkdir(state, 0o700))
	gitIn(t, base, "init", "-q", repo)
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, idx.Close()) })
	ctx := t.Context()
	s := &Server{ctx: ctx, cfg: Config{StateDir: state}, index: idx, treeWrite: make(chan struct{}, 1), treeReads: make(chan struct{}, 1)}
	var p catalog.Logical
	if linked {
		parentTree, err := s.agentWorktree(repo)
		require.NoError(t, err)
		_, err = idx.BeginCreate(ctx, catalog.Intent{OperationID: "parent", Instance: "main", Kind: "fake", Namespace: "test", CWD: parentTree.Cwd, ProjectCWD: repo})
		require.NoError(t, err)
		p, err = idx.CommitCreate(ctx, "parent", "main", driver.Metadata{Key: agentKey("parent"), CWD: parentTree.Cwd})
		require.NoError(t, err)
	} else {
		p, _, err = idx.Observe(ctx, "main", driver.Metadata{Key: agentKey("parent"), CWD: repo})
		require.NoError(t, err)
	}
	w, err := s.agentWorktree(p.CWD)
	require.NoError(t, err)
	past := time.Now().Add(-time.Minute)
	require.NoError(t, os.Chtimes(filepath.Join(w.Cwd, ".git"), past, past))
	_, err = idx.BeginCreate(ctx, catalog.Intent{OperationID: "op", Instance: "main", Kind: "fake", Namespace: "test", CWD: w.Cwd, ProjectCWD: repo, DelegatedBy: p.ID})
	require.NoError(t, err)
	child, err := idx.CommitCreate(ctx, "op", "main", driver.Metadata{Key: agentKey("child"), CWD: w.Cwd})
	require.NoError(t, err)
	writeFile(t, filepath.Join(child.CWD, "untracked"), "local")
	return s, p, child
}

func agentKey(id string) driver.NativeKey {
	return driver.NativeKey{Kind: "fake", Namespace: "test", ID: id}
}

func tombstoneCheckout(t *testing.T, s *Server, p, c catalog.Logical) {
	t.Helper()
	require.NoError(t, s.index.RecordDeletion(t.Context(), c.ID, agentKey("child")))
	require.NoError(t, s.index.RecordDeletion(t.Context(), p.ID, agentKey("parent")))
}

func TestSubagentWorktreeForkPublication(t *testing.T) {
	s, parent, child := agentCheckout(t)
	ctx := t.Context()
	id := s.subagentWorktreeIdentity(ctx, parent, child)
	require.That(t, id != "")
	release, err := s.index.PinForkWorktree(ctx, child.ID, child.CWD)
	require.NoError(t, err)
	require.That(t, s.subagentWorktreeIdentity(ctx, parent, child) == "", "selected during fork publication")
	// Even if both histories disappear after the last native fork validation,
	// a persisted but not yet observed fork still needs this directory.
	tombstoneCheckout(t, s, parent, child)
	require.That(t, !s.removeSessionWorktree(ctx, parent, child, id, nil), "removed during publication")
	fork, _, err := s.index.Observe(ctx, "main", driver.Metadata{Key: agentKey("fork"), CWD: child.CWD})
	require.NoError(t, err)
	release()
	require.That(t, !s.removeSessionWorktree(ctx, parent, child, id, nil), "removed fork directory")
	require.NoError(t, s.index.RecordDeletion(ctx, fork.ID, agentKey("fork")))
	require.That(t, s.index.WorktreeExclusive(ctx, child.CWD, ""), "fork pin leaked")
	_, err = s.index.PinForkWorktree(ctx, child.ID, child.CWD)
	require.That(t, err != nil, "pinned a deleted source")
}

func TestSubagentWorktreeRemoval(t *testing.T) {
	s, p, c := agentCheckout(t)
	ctx := t.Context()
	id := s.subagentWorktreeIdentity(ctx, p, c)
	require.That(t, id != "" && id == s.subagentWorktreeIdentity(ctx, p, c), "unstable selection")
	require.That(t, !s.removeSessionWorktree(ctx, p, c, id, nil), "removed before tombstones")
	tombstoneCheckout(t, s, p, c)
	require.That(t, !s.removeSessionWorktree(ctx, p, c, "", nil), "empty identity authorized removal")
	require.That(t, s.removeSessionWorktree(ctx, p, c, id, nil), "checkout not removed")
	_, err := os.Stat(c.CWD)
	require.That(t, errors.Is(err, os.ErrNotExist), err)
	gitIn(t, p.CWD, "show-ref", "--verify", "refs/heads/"+filepath.Base(c.CWD))
}

func TestSubagentWorktreeLinkedParent(t *testing.T) {
	s, p, c := agentCheckoutWithParent(t, true)
	ctx := t.Context()
	id := s.subagentWorktreeIdentity(ctx, p, c)
	require.That(t, id != "", "linked parent blocked a distinct child checkout")
	require.NoError(t, s.index.RecordDeletion(ctx, c.ID, agentKey("child")))
	require.That(t, !s.removeSessionWorktree(ctx, p, c, id, nil), "removed before parent tombstone")
	require.NoError(t, s.index.RecordDeletion(ctx, p.ID, agentKey("parent")))
	require.That(t, s.removeSessionWorktree(ctx, p, c, id, nil), "child retained")
	_, err := os.Stat(c.CWD)
	require.That(t, errors.Is(err, os.ErrNotExist), err)
	gitIn(t, p.CWD, "show-ref", "--verify", "refs/heads/"+filepath.Base(c.CWD))
	_, err = os.Stat(filepath.Join(p.CWD, ".git"))
	require.NoError(t, err)
}

func TestSubagentWorktreeShared(t *testing.T) {
	for _, name := range []string{"archived fork", "nested alias", "sibling", "pending project"} {
		t.Run(name, func(t *testing.T) {
			s, p, c := agentCheckout(t)
			ctx := t.Context()
			id := s.subagentWorktreeIdentity(ctx, p, c)
			require.That(t, id != "")
			other := agentKey("other")
			switch name {
			case "archived fork":
				l, _, err := s.index.Observe(ctx, "main", driver.Metadata{Key: other, CWD: c.CWD})
				require.NoError(t, err)
				require.NoError(t, s.index.NoteFork(ctx, other, agentKey("child")))
				require.NoError(t, s.index.Hide(ctx, l.ID, true))
			case "nested alias":
				alias := filepath.Join(t.TempDir(), "alias")
				require.NoError(t, os.Symlink(c.CWD, alias))
				_, _, err := s.index.Observe(ctx, "elsewhere", driver.Metadata{Key: other, CWD: filepath.Join(alias, "sub", "missing")})
				require.NoError(t, err)
			case "sibling", "pending project":
				i := catalog.Intent{OperationID: "other", Kind: "fake", Namespace: "test", Instance: "main", CWD: c.CWD, ProjectCWD: p.CWD, DelegatedBy: p.ID}
				if name == "pending project" {
					i.CWD, i.ProjectCWD, i.DelegatedBy = t.TempDir(), c.CWD, ""
				}
				_, err := s.index.BeginCreate(ctx, i)
				require.NoError(t, err)
			}
			require.That(t, s.subagentWorktreeIdentity(ctx, p, c) == "", "shared checkout selected")
			tombstoneCheckout(t, s, p, c)
			require.That(t, !s.removeSessionWorktree(ctx, p, c, id, nil), "ignored new reference")
			_, err := os.Stat(filepath.Join(c.CWD, "untracked"))
			require.NoError(t, err)
		})
	}
}

func TestSubagentWorktreeIdentity(t *testing.T) {
	s, p, c := agentCheckout(t)
	ctx := t.Context()
	id := s.subagentWorktreeIdentity(ctx, p, c)
	require.That(t, id != "")
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(c.CWD, alias))
	for _, cwd := range []string{c.CWD, alias} {
		parent := p
		parent.CWD, parent.ProjectCWD = cwd, p.CWD
		require.That(t, s.subagentWorktreeIdentity(ctx, parent, c) == "", "inherited checkout selected")
	}
	other := c
	other.DelegatedBy = ""
	require.That(t, s.subagentWorktreeIdentity(ctx, p, other) == "", "non-delegated checkout selected")
	marker := filepath.Join(c.CWD, ".git")
	info, err := os.Stat(marker)
	require.NoError(t, err)
	created := time.UnixMilli(c.Created)
	require.NoError(t, os.Chtimes(marker, created, created))
	require.That(t, s.subagentWorktreeIdentity(ctx, p, c) == "", "did not prove creation order")
	// Preserve marker contents and timestamp, but not its inode.
	require.NoError(t, os.Rename(marker, marker+".saved"))
	data, err := os.ReadFile(marker + ".saved")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(marker, data, 0o600))
	require.NoError(t, os.Chtimes(marker, info.ModTime(), info.ModTime()))
	require.That(t, s.subagentWorktreeIdentity(ctx, p, c) != id, "replacement reused selection")
	tombstoneCheckout(t, s, p, c)
	require.That(t, !s.removeSessionWorktree(ctx, p, c, id, nil), "removed replacement")
	_, err = os.Stat(marker)
	require.NoError(t, err)
}

func TestSubagentWorktreeRoot(t *testing.T) {
	for _, name := range []string{"replaced root", "nested checkout", "wrong backlink", "locked"} {
		t.Run(name, func(t *testing.T) {
			s, p, c := agentCheckout(t)
			ctx := t.Context()
			id := s.subagentWorktreeIdentity(ctx, p, c)
			require.That(t, id != "")
			switch name {
			case "replaced root":
				// The same gitfile still has a valid backlink at its old path.
				require.NoError(t, os.Rename(c.CWD, c.CWD+".old"))
				require.NoError(t, os.Mkdir(c.CWD, 0o700))
				require.NoError(t, os.Rename(filepath.Join(c.CWD+".old", ".git"), filepath.Join(c.CWD, ".git")))
			case "nested checkout":
				gitIn(t, p.CWD, "worktree", "add", "--detach", filepath.Join(c.CWD, "nested"))
				require.That(t, s.subagentWorktreeIdentity(ctx, p, c) == "", "would remove another checkout")
			case "wrong backlink":
				other, err := s.agentWorktree(p.CWD)
				require.NoError(t, err)
				data, err := os.ReadFile(filepath.Join(other.Cwd, ".git"))
				require.NoError(t, err)
				marker := filepath.Join(c.CWD, ".git")
				info, err := os.Stat(marker)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(marker, data, 0o600))
				require.NoError(t, os.Chtimes(marker, info.ModTime(), info.ModTime()))
				require.That(t, s.subagentWorktreeIdentity(ctx, p, c) == "", "copied gitfile accepted")
			case "locked":
				gitIn(t, p.CWD, "worktree", "lock", c.CWD)
			}
			tombstoneCheckout(t, s, p, c)
			require.That(t, !s.removeSessionWorktree(ctx, p, c, id, nil), "unexpected success")
			_, err := os.Stat(filepath.Join(c.CWD, ".git"))
			require.NoError(t, err)
		})
	}
}

func TestSubagentWorktreeConcurrentObservation(t *testing.T) {
	s, p, c := agentCheckout(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	id := s.subagentWorktreeIdentity(ctx, p, c)
	require.That(t, id != "")
	tombstoneCheckout(t, s, p, c)
	bin := t.TempDir()
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	t.Setenv("REAL_GIT", git)
	t.Setenv("BARRIER", bin)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(`#!/bin/sh
case "$*" in *"worktree remove"*)
  touch "$BARRIER/removing"
  while [ ! -e "$BARRIER/go" ]; do sleep 0.01; done;;
esac
exec "$REAL_GIT" "$@"
`), 0o700))
	done := make(chan bool, 1)
	go func() { done <- s.removeSessionWorktree(ctx, p, c, id, nil) }()
	for {
		if _, err := os.Stat(filepath.Join(bin, "removing")); err == nil {
			break
		}
		select {
		case <-done:
			t.Fatal("did not reach Git removal")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	_, _, err = s.index.Observe(ctx, "main", driver.Metadata{Key: agentKey("late"), CWD: c.CWD})
	require.That(t, errors.Is(err, catalog.ErrConflict), err)
	_, changed, err := s.index.Observe(ctx, "main", driver.Metadata{Key: agentKey("unrelated"), CWD: p.CWD})
	require.That(t, err == nil && changed, err)
	writeFile(t, filepath.Join(bin, "go"), "")
	require.That(t, <-done, "Git removal failed")
}
