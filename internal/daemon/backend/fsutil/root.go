// Package fsutil provides safe rooted file reads shared by backend adapters.
package fsutil

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

// ErrUntrusted reports that a path failed owner-trust or symlink verification.
var ErrUntrusted = errors.New("path ownership not verified")

// ReadRootFile reads a regular file beneath dir without following symlinks on
// intermediate components or the target, checking optional metadata predicates
// and descriptor identity against a bounded byte limit.
func ReadRootFile(dir, rel string, limit int64, check func(os.FileInfo) error) ([]byte, os.FileInfo, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	for p := filepath.Dir(rel); p != "."; p = filepath.Dir(p) {
		st, err := root.Lstat(p)
		if err != nil {
			return nil, nil, err
		}
		if !st.IsDir() {
			return nil, nil, errors.New("invalid directory component")
		}
	}
	before, err := root.Lstat(rel)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > limit {
		return nil, nil, errors.New("invalid source file")
	}
	if check != nil {
		if err := check(before); err != nil {
			return nil, nil, err
		}
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, before) || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, nil, errors.New("unreadable source file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, nil, errors.New("unreadable source file")
	}
	return raw, st, nil
}
