package catalog

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
)

// One owner per (Git common directory, local ref). Checkout is a keyed
// filesystem identity, not a reusable path or a session display name.
func (s *Store) RecordBranch(ctx context.Context, key, checkout, origin, base string) error {
	return s.write(ctx, func(tx *writeTx) error {
		tx.exec(`INSERT OR REPLACE INTO meta(key,value) VALUES(?,?)`, "managed-branch:"+key, checkout+":"+origin+":"+base)
		return nil
	})
}

func (s *Store) ManagedBranch(ctx context.Context, key, checkout string) (origin, base string) {
	v, err := scalar[string](s.rd.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, "managed-branch:"+key))
	owner, record, ok := strings.Cut(v, ":")
	if err != nil || !ok || owner != checkout {
		return "", ""
	}
	origin, base, _ = strings.Cut(record, ":")
	return origin, base
}

// Retire the original grant even if the user switched branches. A checkout
// created later with the same name has a different identity.
func (s *Store) ForgetCheckout(ctx context.Context, checkout string) error {
	return s.write(ctx, func(tx *writeTx) error {
		tx.exec(`DELETE FROM meta WHERE key GLOB 'managed-branch:*' AND value GLOB ?`, checkout+":*")
		return nil
	})
}

type worktreeGuard struct {
	root string
	info os.FileInfo
}

// ReserveWorktree fences new references while the daemon rechecks ownership
// and runs Git. Borrowing the sole writer drains earlier transactions and
// publishes the guard before the next writeTx starts. No connection or lock
// is retained by the caller. The daemon serializes removals with treeWrite.
func (s *Store) ReserveWorktree(ctx context.Context, root string) func() {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil
	}
	defer conn.Close()
	g := &worktreeGuard{root, info}
	if !s.removing.CompareAndSwap(nil, g) {
		return nil
	}
	return func() { s.removing.CompareAndSwap(g, nil) }
}

// PinForkWorktree covers the gap between a native fork becoming durable and
// its observation in sessions. Keep the pin across a crash or unknown outcome.
// Starting a pin and tombstoning its source use the same catalog writer.
func (s *Store) PinForkWorktree(ctx context.Context, source, cwd string) (func(), error) {
	key := "fork-worktree:" + rand.Text()
	err := s.write(ctx, func(tx *writeTx) error {
		if tx.removing != nil && tx.removing.references(cwd) {
			return ErrConflict
		}
		tx.update(`INSERT INTO meta(key,value) SELECT ?,cwd FROM sessions
			WHERE logical_id=? AND cwd=? AND availability='available' AND hidden=0 AND delegated_by IS NOT NULL`, key, source, cwd)
		return tx.err
	})
	if err != nil {
		return nil, err
	}
	return func() {
		// Failure to release only prevents cleanup; it cannot grant a removal.
		_, _ = s.db.ExecContext(context.WithoutCancel(ctx), `DELETE FROM meta WHERE key=?`, key)
	}, nil
}

// WorktreeExclusive includes hidden sessions, drafts and unresolved creates,
// regardless of project, backend or fork ancestry. Release the database reader
// before resolving aliases on the filesystem.
// During group selection childID can exempt the selected published child;
// before removal it must be empty. Drafts and pending fork pins always count.
func (s *Store) WorktreeExclusive(ctx context.Context, root, childID string) bool {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return false
	}
	g := worktreeGuard{root, info}
	paths, err := collect(ctx, s.rd, nil, func(r row) (p [3]string, err error) {
		err = r.Scan(&p[0], &p[1], &p[2])
		return
	}, `SELECT raw_cwd,cwd,project_cwd FROM sessions WHERE `+delegationSession+`
		AND NOT (logical_id=? AND state='visible' AND delegated_by IS NOT NULL AND cwd=?)
		UNION SELECT value,value,'' FROM meta WHERE key GLOB 'fork-worktree:*'`, childID, root)
	if err != nil {
		return false
	}
	for _, p := range paths {
		if ctx.Err() != nil || g.conflicts(p[0], p[1], p[2]) {
			return false
		}
	}
	return ctx.Err() == nil
}

// A native path containing symlink/.. can resolve differently before and
// after lexical cleaning. Both it and the indexed CWD must remain usable.
func (g worktreeGuard) conflicts(raw, cwd, project string) bool {
	return g.references(cwd) || raw != cwd && g.references(raw) || project != cwd && g.references(project)
}

func (g worktreeGuard) references(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	if rel, err := filepath.Rel(g.root, path); err == nil && filepath.IsLocal(rel) {
		return true
	}
	// A subdirectory may already have disappeared. Resolve the longest
	// existing prefix, including symlinks to descendants of the checkout.
	for {
		real, err := filepath.EvalSymlinks(path)
		if err == nil {
			path = real
			break
		}
		if !os.IsNotExist(err) {
			return true
		}
		path = strings.TrimRight(path, string(filepath.Separator))
		if _, err := os.Lstat(path); !os.IsNotExist(err) { // dangling symlink or inaccessible
			return true
		}
		// Dir would clean symlink/.. before the next resolution.
		path, _ = filepath.Split(path)
		if path == "" {
			return true
		}
	}
	for {
		info, err := os.Stat(path)
		if err != nil || os.SameFile(info, g.info) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}
