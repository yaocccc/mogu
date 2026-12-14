package plugin

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

const maxSource = 64 << 10

func safe(info os.FileInfo) bool {
	return info != nil && info.Mode().Perm()&0022 == 0 && owned(info)
}

// source accepts exactly one entry point. Never surface OS errors, which
// may contain private state paths, in plugin diagnostics.
func source(dir, id string) ([]byte, error) {
	invalid := errors.New("missing, ambiguous or unsafe plugin source")
	if st, err := os.Lstat(dir); err != nil || !safe(st) || !st.IsDir() {
		return nil, invalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, invalid
	}
	defer root.Close()
	if st, err := root.Lstat("plugins"); err != nil || !safe(st) || !st.IsDir() {
		return nil, invalid
	}
	path := filepath.Join("plugins", id)
	if st, err := root.Lstat(path); err == nil {
		if !safe(st) || !st.IsDir() {
			return nil, invalid
		}
		if _, err := root.Lstat(path + ".lua"); !errors.Is(err, os.ErrNotExist) {
			return nil, invalid
		}
		path = filepath.Join(path, "init.lua")
	} else if errors.Is(err, os.ErrNotExist) {
		path += ".lua"
	} else {
		return nil, invalid
	}
	st, err := root.Lstat(path)
	if err != nil || !safe(st) || !st.Mode().IsRegular() || st.Size() > maxSource {
		return nil, invalid
	}
	f, err := root.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !safe(opened) || !os.SameFile(st, opened) {
		return nil, invalid
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSource+1))
	if err != nil || len(b) > maxSource {
		return nil, invalid
	}
	return b, nil
}
