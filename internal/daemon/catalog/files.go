package catalog

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
)

var errUnsafe = errors.New("unsafe logical index path: require owned private directories and regular files, no links")

// Check ancestors before creating a directory or opening SQLite (which opens
// its own journal by name). A root-owned sticky temp directory is OK: other
// users cannot replace our child there. Never follow a configuration symlink.
func checkDir(path string, private bool) error {
	parent := filepath.Dir(path)
	if parent != path {
		if err := checkDir(parent, false); err != nil {
			return err
		}
	}
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err = os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		st, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	own, root, _ := ownership(st)
	if !st.IsDir() || (!own && !root) {
		return errUnsafe
	}
	if st.Mode().Perm()&0022 != 0 && !(root && st.Mode()&os.ModeSticky != 0 && !private) {
		return errUnsafe
	}
	if private && (!own || st.Mode().Perm() != 0700) {
		return errUnsafe
	}
	return nil
}

func privateFile(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	own, _, single := ownership(st)
	if !own || !single || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return errUnsafe
	}
	return nil
}

var backupTemp = regexp.MustCompile(`^\.backup-v(-?[0-9]+)-[0-9]+$`)

// A checkpointed snapshot is linked only after fsync. Recover solely the exact
// publication pair inside the checked private directory, never an extra link
// to the active DB, journal, or an unrelated file. Stat_t.Nlink has different
// widths across Unix platforms; unknown metadata fails closed.
func (f indexFormat) recoverPublication(dir, name string) (bool, error) {
	parts := backupTemp.FindStringSubmatch(name)
	if parts == nil {
		return false, nil
	}
	tmp := filepath.Join(dir, name)
	st, err := os.Lstat(tmp)
	if err != nil {
		return false, err
	}
	own, _, single := ownership(st)
	if single {
		return false, nil
	}
	if !own || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return false, errUnsafe
	}
	sys := reflect.Indirect(reflect.ValueOf(st.Sys()))
	if sys.Kind() != reflect.Struct {
		return false, errUnsafe
	}
	n := sys.FieldByName("Nlink")
	if !n.CanUint() || n.Uint() != 2 {
		return false, errUnsafe
	}
	dst := filepath.Join(dir, name[1:]+".sqlite")
	other, err := os.Lstat(dst)
	if err != nil || !os.SameFile(st, other) {
		return false, errUnsafe
	}
	index := filepath.Join(dir, "index.sqlite")
	if err = privateFile(index); err != nil {
		return false, err
	}
	if err = f.verifyBackupPair(index, dst, parts[1]); err != nil {
		return false, err
	}
	if err = os.Remove(tmp); err != nil {
		return false, err
	}
	return true, privateFile(dst)
}

func (format indexFormat) prepare(state string) (path string, fresh bool, err error) {
	abs, err := filepath.Abs(state)
	if err != nil {
		return "", false, err
	}
	if err := checkDir(abs, true); err != nil {
		return "", false, err
	}
	dir := filepath.Join(abs, "sessions")
	if err := checkDir(dir, true); err != nil {
		return "", false, err
	}
	path = filepath.Join(dir, "index.sqlite")
	es, err := os.ReadDir(dir)
	if err != nil {
		return "", false, err
	}
	// A backup (even a not-yet-published one) is evidence of an existing
	// installation. Never fabricate new membership when its index is lost.
	if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
		for _, entry := range es {
			if strings.HasPrefix(strings.TrimPrefix(entry.Name(), "."), "backup-v") {
				return "", false, errors.New("index missing while backup exists; preserve index directory and restore a compatible backup")
			}
		}
	}
	found, sidecar := false, false
	for _, e := range es {
		n := e.Name()
		if recovered, e := format.recoverPublication(dir, n); e != nil {
			return "", false, e
		} else if recovered {
			continue
		}
		if n == "index.sqlite" || strings.HasPrefix(n, "index.sqlite-") || strings.HasPrefix(n, "backup-v") || strings.HasPrefix(n, ".backup-v") {
			if err = privateFile(filepath.Join(dir, n)); err != nil {
				// Another connection's rollback journal can be removed between
				// ReadDir and Lstat; a sidecar that is gone needs no check.
				if errors.Is(err, os.ErrNotExist) && strings.HasPrefix(n, "index.sqlite-") {
					continue
				}
				return "", false, err
			}
			found = found || n == "index.sqlite"
			sidecar = sidecar || strings.HasPrefix(n, "index.sqlite-")
		}
	}
	if found {
		return path, false, nil
	}
	if sidecar {
		return "", false, errors.New("index missing while journal exists; preserve index directory for recovery")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return "", false, err
	}
	return path, true, f.Close()
}
