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

// Discovery and activation must enforce the same directory checks.
func pluginRoot(dir string) (*os.Root, error) {
	if st, err := os.Lstat(dir); err != nil || !safe(st) || !st.IsDir() {
		return nil, invalidSource
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, invalidSource
	}
	defer root.Close()
	st, err := root.Lstat("plugins")
	if err != nil || !safe(st) || !st.IsDir() {
		return nil, invalidSource
	}
	plugins, err := root.OpenRoot("plugins")
	if err != nil {
		return nil, invalidSource
	}
	if current, err := plugins.Stat("."); err != nil || !safe(current) || !os.SameFile(st, current) {
		plugins.Close()
		return nil, invalidSource
	}
	return plugins, nil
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
