//go:build unix

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// clean accepts prefixes. ValidID alone is only a filename check.
var fullID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (s Scope) OwnsDeletionKey(k driver.NativeKey) bool {
	return fullID.MatchString(k.ID) && s.Check(k) == nil
}

func (sc Scope) DeletionSelection(k driver.NativeKey) os.FileInfo {
	if !sc.OwnsDeletionKey(k) || checkDirOwned(sc.ConversationsDir()) != nil {
		return nil
	}
	st, err := checkRegularOwned(sc.ConversationPath(k.ID))
	if err != nil || !session.SingleLink(st) || st.Mode().Perm()&0022 != 0 {
		return nil
	}
	return st
}

// DeletionSnapshot requires a complete, quiescent file/summary inventory.
// Discovery is intentionally more permissive: it omits children, skips broken
// entries and can report ErrNotFound even for an existing database.
type DeletionSnapshot struct {
	root, dir, summaries os.FileInfo
	files                map[string]os.FileInfo
}

func (s DeletionSnapshot) Missing(id string) bool { return s.files[id] == nil }

// Check the very file verified in the initial inventory, not a fresh stat.
// A writer can flush on close but must not replace or truncate the selection.
func (s DeletionSnapshot) Selected(id string, floor os.FileInfo) bool {
	file := s.files[id]
	return file != nil && floor != nil && os.SameFile(file, floor) && file.Size() >= floor.Size()
}

// Matches allows exactly one transition after clean: the selected DB and its
// summary disappear. A replacement store is never evidence of deletion.
func (s DeletionSnapshot) Matches(next DeletionSnapshot, removedID string) bool {
	if !os.SameFile(s.root, next.root) || !os.SameFile(s.dir, next.dir) || !os.SameFile(s.summaries, next.summaries) {
		return false
	}
	if removedID == "" {
		return sameFileVersion(s.summaries, next.summaries) && maps.EqualFunc(s.files, next.files, sameFileVersion)
	}
	if s.Missing(removedID) || !next.Missing(removedID) || len(next.files)+1 != len(s.files) {
		return false
	}
	for id, info := range next.files {
		if s.Missing(id) || !sameFileVersion(s.files[id], info) {
			return false
		}
	}
	return true
}

// PreviewSidecars pins the only extra files observed after a 1.6.4 dry run.
// A previous dry run can leave this pair. After clean require both absent.
type PreviewSidecars struct{ wal, shm os.FileInfo }

func (d *Deletion) PreviewSidecars() (PreviewSidecars, error) {
	return d.store.scope.previewSidecars()
}

func (sc Scope) previewSidecars() (PreviewSidecars, error) {
	if err := sc.Verify(); err != nil {
		return PreviewSidecars{}, err
	}
	path := sc.SummariesPath()
	if _, err := os.Lstat(path + "-journal"); !os.IsNotExist(err) {
		return PreviewSidecars{}, driver.ErrDeleteUnsupported
	}
	wal, walErr := checkRegularOwned(path + "-wal")
	shm, shmErr := checkRegularOwned(path + "-shm")
	if os.IsNotExist(walErr) && os.IsNotExist(shmErr) {
		return PreviewSidecars{}, nil
	}
	if walErr != nil || shmErr != nil || wal.Size() != 0 || shm.Size() != 32768 ||
		!session.SingleLink(wal) || !session.SingleLink(shm) || (wal.Mode()|shm.Mode()).Perm()&0022 != 0 {
		return PreviewSidecars{}, ErrOwnership
	}
	// An external SQLite client can hold WAL-index locks even before
	// writing the first frame. Only probe under exclusive admission: closing
	// this descriptor drops this process's POSIX locks. This is a point-in-time
	// check, not exclusion against an independent writer starting later.
	f, err := os.OpenFile(path+"-shm", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return PreviewSidecars{}, ErrOwnership
	}
	defer f.Close()
	info, err := f.Stat()
	lock := unix.Flock_t{Type: unix.F_WRLCK}
	if err != nil || !sameFileVersion(shm, info) || unix.FcntlFlock(f.Fd(), unix.F_GETLK, &lock) != nil || lock.Type != unix.F_UNLCK {
		return PreviewSidecars{}, ErrOwnership
	}
	return PreviewSidecars{wal, shm}, nil
}

func (p PreviewSidecars) matches(sc Scope) bool {
	now, err := sc.previewSidecars()
	return err == nil && (p.wal == nil) == (now.wal == nil) && p.AllowsPreview(now)
}

// A dry run may introduce an empty pair, never change an existing one.
func (p PreviewSidecars) AllowsPreview(next PreviewSidecars) bool {
	return p.wal == nil || next.wal != nil && sameFileVersion(p.wal, next.wal) && sameFileVersion(p.shm, next.shm)
}

func (d *Deletion) Forget(id string) { d.store.forgetVerified(id) }

func (d *Deletion) Inspect(ctx context.Context, k driver.NativeKey, cwd string, preview PreviewSidecars) (DeletionSnapshot, error) {
	s := d.store
	var snap DeletionSnapshot
	if err := ctx.Err(); err != nil {
		return snap, err
	}
	sc := s.scope
	if !sc.OwnsDeletionKey(k) || !driver.ValidMetadataCWD(cwd) || !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return snap, ErrOwnership
	}
	root, _, err := fsutil.CheckTrustedRoot(sc.Root(), false)
	if err != nil {
		return snap, ErrOwnership
	}
	// clean also deletes pre-compact backups. They are not covered by the
	// user's single native confirmation. Never read through a backup symlink.
	if _, err := os.Lstat(filepath.Join(sc.Root(), "conversations_precompact")); !os.IsNotExist(err) {
		return snap, driver.ErrDeleteUnsupported
	}
	path := sc.SummariesPath()
	info, err := checkRegularOwned(path)
	if err != nil || !session.SingleLink(info) || info.Mode().Perm()&0022 != 0 || !preview.matches(sc) {
		return snap, ErrOwnership
	}
	// With no WAL frames to read, use immutable even when an empty pair
	// exists. SQLite must not initialize, update or remove either sidecar.
	db, err := sql.Open("sqlite", sqliteURI(path, "mode=ro&immutable=1&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)"))
	if err != nil {
		return snap, ErrOwnership
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	tables, err := queryTables(ctx, db, "conversation_summaries", "conversation_parents")
	if err != nil || !tables["conversation_summaries"] {
		return snap, ErrOwnership
	}
	dir, err := os.Lstat(sc.ConversationsDir())
	if err != nil || !fsutil.TrustedDir(dir, true) {
		return snap, ErrOwnership
	}
	snap = DeletionSnapshot{root: root, dir: dir, summaries: info, files: make(map[string]os.FileInfo)}
	f, err := os.Open(sc.ConversationsDir())
	if err != nil {
		return snap, ErrOwnership
	}
	entries, err := f.ReadDir(maxVerifiedCache + 1)
	_ = f.Close()
	if err != nil && err != io.EOF || len(entries) > maxVerifiedCache {
		return snap, ErrOwnership
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return snap, err
		}
		id, ok := strings.CutSuffix(entry.Name(), ".db")
		if !ok || !fullID.MatchString(id) {
			return snap, ErrOwnership // includes sidecars, aliases and prefix collisions
		}
		info, err := checkRegularOwned(sc.ConversationPath(id))
		if err != nil || !session.SingleLink(info) || info.Mode().Perm()&0022 != 0 {
			return snap, ErrOwnership
		}
		snap.files[id] = info
	}
	if err := snap.checkReferences(ctx, db, k.ID, tables["conversation_parents"]); err != nil {
		return snap, err
	}
	if err := s.checkDeleteTarget(ctx, db, k.ID, cwd, snap.files[k.ID]); err != nil {
		return snap, err
	}
	after, err := os.Lstat(sc.ConversationsDir())
	current, _, rootErr := fsutil.CheckTrustedRoot(sc.Root(), false)
	latest, statErr := checkRegularOwned(path)
	if err != nil || !sameFileVersion(dir, after) || rootErr != nil || !sameFileVersion(root, current) ||
		statErr != nil || !session.SingleLink(latest) || !sameFileVersion(info, latest) || !preview.matches(sc) {
		return snap, ErrOwnership
	}
	return snap, ctx.Err()
}

// Parent and spawner projections can carry edges independently. Check both
// directions, including parent-only rows and references to a missing target.
func (s DeletionSnapshot) checkReferences(ctx context.Context, db *sql.DB, target string, parents bool) error {
	// An absent optional parent table is different from an unrecognized
	// projection. Also refuse triggers that could mutate unrelated rows.
	var unsafe, hasSpawner, hasLevel bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='trigger' OR
		(name='conversation_parents' COLLATE NOCASE AND (type!='table' OR name!='conversation_parents'))),
		EXISTS(SELECT 1 FROM pragma_table_xinfo('conversation_summaries') WHERE name='spawner_conversation_id' COLLATE NOCASE),
		EXISTS(SELECT 1 FROM pragma_table_xinfo('conversation_summaries') WHERE name='non_top_level' COLLATE NOCASE)`).Scan(&unsafe, &hasSpawner, &hasLevel)
	if err != nil || unsafe {
		return ErrOwnership
	}
	spawner, level := "''", "0"
	if hasSpawner {
		spawner = "spawner_conversation_id"
	}
	if hasLevel {
		level = "CASE WHEN typeof(non_top_level)='integer' THEN non_top_level END"
	}
	query := `SELECT conversation_id, parent_conversation_id, ` + spawner + ", " + level + `, 1 FROM conversation_summaries`
	if parents {
		query += ` UNION ALL SELECT conversation_id, parent_id, '', 0, 0 FROM conversation_parents`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return ErrOwnership
	}
	defer rows.Close()
	seen := make(map[string]bool)
	for rows.Next() {
		var id, parent, spawnedBy string
		var nonTop, summary bool
		if rows.Scan(&id, &parent, &spawnedBy, &nonTop, &summary) != nil {
			return ErrOwnership
		}
		if parent == target || spawnedBy == target || id == target && (parent != "" || spawnedBy != "" || nonTop) {
			return driver.ErrThreadReferenced
		}
		if s.Missing(id) || parent != "" && s.Missing(parent) || spawnedBy != "" && s.Missing(spawnedBy) || summary && seen[id] {
			return ErrOwnership
		}
		if summary {
			seen[id] = true
		}
	}
	if rows.Err() != nil || len(seen) != len(s.files) {
		return ErrOwnership
	}
	return nil
}

// Never follow an alias into a different conversation's media. A missing
// DB is insufficient evidence of deletion if the upload tree still exists.
func (sc Scope) checkUploads(id string, missing bool) error {
	path := sc.Root()
	for _, part := range []string{"brain", id, ".user_uploaded"} {
		path = filepath.Join(path, part)
		if err := checkDirOwned(path); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return ErrOwnership
		}
	}
	if missing {
		return ErrOwnership
	}
	return nil
}

func (s *Store) checkDeleteTarget(ctx context.Context, db *sql.DB, id, cwd string, file os.FileInfo) error {
	if err := s.scope.checkUploads(id, file == nil); err != nil {
		return err
	}
	// In 1.6.4 the summary source is empty. The CLI discriminator (17)
	// and cascade ID must come from the verified trajectory, never the index.
	var workspace string
	var idle bool
	err := db.QueryRowContext(ctx, `SELECT workspace_uris, typeof(not_fully_idle)='integer' AND not_fully_idle=0
		FROM conversation_summaries WHERE conversation_id=? COLLATE BINARY AND source='' COLLATE BINARY
		AND app_data_dir='antigravity-cli' COLLATE BINARY AND octet_length(workspace_uris)<=?`, id, maxTitleMetadata).Scan(&workspace, &idle)
	// Require a working native schema even to confirm a hidden absence.
	if file == nil {
		if _, statErr := os.Lstat(s.scope.ConversationPath(id)); os.IsNotExist(statErr) && err == sql.ErrNoRows {
			return nil
		}
		return ErrOwnership
	}
	var uris []string
	if err != nil || json.Unmarshal([]byte(workspace), &uris) != nil || len(uris) != 1 || fileURIToPath(uris[0]) != cwd {
		return ErrOwnership
	}
	if !idle {
		return driver.ErrBusy
	}
	// Already exclusive: never reacquire reader admission or fall back to WAL.
	conv, err := openSQLite(ctx, s.scope.ConversationPath(id), true, "trajectory_meta", "steps", "trajectory_metadata_blob")
	if err != nil {
		return ErrOwnership
	}
	defer conv.Close()
	blobCWD, _, err := verifyConversationMeta(ctx, conv, id, true)
	if err != nil {
		return ErrOwnership
	}
	actual, err := resolveCWD(blobCWD, cwd)
	var count int
	var integerSource bool
	if err != nil || !conv.immutable || !sameFileVersion(file, conv.info) || actual != cwd ||
		conv.QueryRowContext(ctx, `SELECT count(*), typeof(source)='integer' FROM trajectory_meta`).Scan(&count, &integerSource) != nil ||
		count != 1 || !integerSource || conv.verify() != nil {
		return ErrOwnership
	}
	return nil
}
