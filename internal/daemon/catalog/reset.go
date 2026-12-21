package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// ResetIndex requires explicit confirmation and the state directory's daemon
// lock. Never open the original with SQLite before the backup is durable:
// even closing a connection can checkpoint and remove a crash survivor's WAL.
func ResetIndex(state string, format driver.IndexFormat) (string, error) {
	f := indexFormat{format}
	if !f.valid() {
		return "", errIndexSchema
	}
	if err := privateFile(filepath.Join(state, "sessions", "index.sqlite")); err != nil {
		return "", err
	}
	path, _, err := f.prepare(state)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	work, err := os.MkdirTemp(dir, ".reset-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	ctx := context.Background()
	snapshot := filepath.Join(work, "index.sqlite")
	version, err := f.resetSnapshot(ctx, path, snapshot)
	if err != nil {
		return "", fmt.Errorf("cannot back up index for reset: %w", err)
	}
	if err := syncPath(snapshot); err != nil {
		return "", err
	}
	// The daemon lock excludes other publishers in this private directory.
	// Never replace an existing backup, even if a temporary suffix recurs.
	name := fmt.Sprintf("backup-v%d-%s.sqlite", version, strings.TrimPrefix(filepath.Base(work), ".reset-"))
	saved := filepath.Join(dir, name)
	if _, err := os.Lstat(saved); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("cannot reserve backup path %s", saved)
	}
	if err := os.Rename(snapshot, saved); err != nil {
		return "", err
	}
	if err := syncPath(dir); err != nil {
		return "", err
	}

	// Build an independent installation. Never give the initializer the old
	// database or its journal, or leave a missing index between two renames.
	fresh, _, err := f.prepare(work)
	if err != nil {
		return "", err
	}
	next, _ := f.openWriter(fresh)
	if err := errors.Join(next.initialize(ctx, fresh, true), next.Close()); err != nil {
		return "", err
	}
	if err := syncPath(fresh); err != nil {
		return "", err
	}
	// Retire the old journals durably before swapping the main file. A crash
	// on either side of the rename must leave a self-contained database.
	old, _ := f.openWriter(path)
	if err := errors.Join(old.checkpoint(ctx), old.Close()); err != nil {
		return "", err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("index journal still present; refusing to reset")
		}
	}
	if err := f.verifyBackupPair(path, saved, strconv.Itoa(version)); err != nil {
		return "", fmt.Errorf("index no longer matches backup: %w", err)
	}
	if err := syncPath(dir); err != nil {
		return "", err
	}
	if err := os.Rename(fresh, path); err != nil {
		return "", err
	}
	return saved, syncPath(dir)
}

func (f indexFormat) resetSnapshot(ctx context.Context, path, snapshot string) (version int, retErr error) {
	// SQLite reconstructs shared memory from the WAL on the private copy.
	for _, suffix := range []string{"", "-wal", "-journal"} {
		src, err := os.Open(path + suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		dst, err := os.OpenFile(snapshot+suffix, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return 0, errors.Join(err, src.Close())
		}
		_, err = io.Copy(dst, src)
		if err := errors.Join(err, dst.Close(), src.Close()); err != nil {
			return 0, err
		}
	}
	s, _ := f.openWriter(snapshot)
	defer func() { retErr = errors.Join(retErr, s.Close()) }()
	var app int
	if err := s.db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return 0, err
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, err
	}
	if app != appID || version < 1 || version >= schemaVersion {
		return 0, errors.New("reset requires a recognized older index")
	}
	_, empty, err := f.indexTables(ctx, s.db, version)
	if err != nil {
		return 0, err
	}
	if empty {
		return 0, errors.New("index is empty; start mogud normally")
	}
	if err := checkIntegrity(ctx, s.db); err != nil {
		return 0, err
	}
	if _, err := indexIdentity(ctx, s.db); err != nil {
		return 0, err
	}
	return version, s.checkpoint(ctx)
}
