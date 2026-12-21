//go:build unix

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/session"
)

const previewSupported = true

func previewPath(cwd, name string) string {
	if !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd || len(name) > 4096 ||
		strings.HasSuffix(name, "/") || strings.HasSuffix(name, "/.") {
		return ""
	}
	// Check before cleaning: never normalize away a traversal or a hidden
	// component. U+FFFD also covers invalid names repaired by encoding/json.
	for _, path := range []string{cwd, name} {
		if !utf8.ValidString(path) || strings.ContainsAny(path, "\\\uFFFD") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
			return ""
		}
		for part := range strings.SplitSeq(path, "/") {
			if strings.HasPrefix(part, ".") && part != "." {
				return ""
			}
		}
	}
	if filepath.IsAbs(name) {
		var err error
		if name, err = filepath.Rel(cwd, name); err != nil {
			return ""
		}
	}
	name = filepath.Clean(name)
	if name == "." || !filepath.IsLocal(name) {
		return ""
	}
	return name
}

// Pin each component, including the cwd itself. Root alone permits in-tree
// symlinks; the single-component Lstat and identity check reject those too.
func openPreview(cfg Config, cwd, path string) (*os.File, os.FileInfo) {
	// Keep configured paths private as well as resolved defaults and overrides.
	private := append([]string{cfg.StateDir, cfg.fileRoot}, cfg.backendRoots...)
	for _, b := range cfg.BackendConfigs {
		if b.Enabled {
			private = append(private, b.Root)
		}
	}
	var excluded []os.FileInfo
	for _, dir := range private {
		if dir != "" {
			if st, err := os.Stat(dir); err == nil {
				excluded = append(excluded, st)
			} else if !os.IsNotExist(err) {
				return nil, nil
			}
		}
	}
	root, err := os.OpenRoot("/")
	if err != nil {
		return nil, nil
	}
	defer func() { root.Close() }()
	dir := filepath.Dir(filepath.Join(cwd, path))
	for part := range strings.SplitSeq(dir, "/") {
		if part == "" {
			continue
		}
		before, err := root.Lstat(part)
		if err != nil || !before.IsDir() {
			return nil, nil
		}
		for _, st := range excluded {
			if os.SameFile(before, st) {
				return nil, nil
			}
		}
		next, err := root.OpenRoot(part)
		if err != nil {
			return nil, nil
		}
		root.Close()
		root = next
		if opened, err := root.Stat("."); err != nil || !os.SameFile(before, opened) {
			return nil, nil
		}
	}
	name := filepath.Base(path)
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || !ownedByUser(st) || !session.SingleLink(st) {
		return nil, nil
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) || !opened.Mode().IsRegular() || !ownedByUser(opened) || !session.SingleLink(opened) {
		f.Close()
		return nil, nil
	}
	return f, opened
}
