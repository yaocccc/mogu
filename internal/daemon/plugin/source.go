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

// Never surface OS errors, which may contain private state paths.
var invalidSource = errors.New("missing, ambiguous or unsafe plugin source")

// openSubdirRoot validates dir and opens dir/sub inside a bounded os.Root,
// checking ownership, permissions, and post-open inode identity.
func openSubdirRoot(dir, sub string, private, create bool) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil || !safe(info) || !info.IsDir() {
		return nil, invalidSource
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, invalidSource
	}
	defer root.Close()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		return nil, invalidSource
	}
	st, err := root.Lstat(sub)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, os.ErrNotExist
		}
		if err = root.Mkdir(sub, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, invalidSource
		}
		st, err = root.Lstat(sub)
	}
	validDir := func(fi os.FileInfo) bool {
		return fi.IsDir() && safe(fi) && (!private || fi.Mode().Perm() == 0700)
	}
	if err != nil || !validDir(st) {
		return nil, invalidSource
	}
	child, err := root.OpenRoot(sub)
	if err != nil {
		return nil, invalidSource
	}
	if opened, err := child.Stat("."); err != nil || !validDir(opened) || !os.SameFile(st, opened) {
		child.Close()
		return nil, invalidSource
	}
	return child, nil
}

// Discovery and activation must enforce the same directory checks.
func pluginRoot(dir string) (*os.Root, error) {
	r, err := openSubdirRoot(dir, "plugins", false, false)
	if err != nil {
		return nil, invalidSource
	}
	return r, nil
}

func source(dir, id string) ([]byte, error) {
	root, err := pluginRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readSource(root, id)
}

// readSource accepts exactly one entry point.
func readSource(root *os.Root, id string) ([]byte, error) {
	if !validID.MatchString(id) {
		return nil, invalidSource
	}
	path := id
	if st, err := root.Lstat(path); err == nil {
		if !safe(st) || !st.IsDir() {
			return nil, invalidSource
		}
		if _, err := root.Lstat(path + ".lua"); !errors.Is(err, os.ErrNotExist) {
			return nil, invalidSource
		}
		path = filepath.Join(path, "init.lua")
	} else if errors.Is(err, os.ErrNotExist) {
		path += ".lua"
	} else {
		return nil, invalidSource
	}
	b, err := readPluginFile(root, path, false)
	if err != nil {
		return nil, invalidSource
	}
	return b, nil
}

// readPluginFile uses the same bounded, no-follow checks for Lua and private
// plugin data. Only a missing file (not a bad directory or symlink) is optional.
func readPluginFile(root *os.Root, path string, private bool) ([]byte, error) {
	valid := func(info os.FileInfo) bool {
		return safe(info) && info.Mode().IsRegular() && info.Size() <= maxSource &&
			(!private || info.Mode().Perm()&0077 == 0)
	}
	st, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	if err != nil || !valid(st) {
		return nil, invalidSource
	}
	f, err := root.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, invalidSource
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !valid(opened) || !os.SameFile(st, opened) {
		return nil, invalidSource
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSource+1))
	if err != nil || len(b) > maxSource {
		return nil, invalidSource
	}
	return b, nil
}
