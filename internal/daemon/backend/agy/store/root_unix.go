//go:build unix

package store

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func trustedDir(i os.FileInfo, leaf bool) bool {
	st, ok := i.Sys().(*syscall.Stat_t)
	if !ok || !i.IsDir() {
		return false
	}
	owned := int(st.Uid) == os.Geteuid()
	if leaf {
		return owned && i.Mode().Perm()&0022 == 0
	}
	return (owned || st.Uid == 0) && i.Mode().Perm()&0022 == 0 || st.Uid == 0 && i.Mode()&os.ModeSticky != 0
}

// resolveTrustedPath resolves symlinks in existing owner-controlled prefixes
// and joins any not-yet-created suffix components so Namespace remains stable
// before and after the native CLI directory is first initialized.
func resolveTrustedPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", ErrOwnership
	}
	parts := strings.Split(filepath.Clean(path), "/")
	p := "/"
	links := 0
	missing := false
	for len(parts) > 0 {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if missing {
				return "", ErrOwnership
			}
			p = filepath.Dir(p)
			continue
		}
		next := filepath.Join(p, part)
		if missing {
			p = next
			continue
		}
		info, err := os.Lstat(next)
		if err != nil {
			if os.IsNotExist(err) {
				// Ensure the last existing parent directory is owner-writable/trusted.
				parent, perr := os.Lstat(p)
				if perr != nil || !trustedDir(parent, false) {
					return "", ErrOwnership
				}
				missing = true
				p = next
				continue
			}
			return "", ErrOwnership
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links++
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok || links > 40 || (st.Uid != 0 && int(st.Uid) != os.Geteuid()) {
				return "", ErrOwnership
			}
			target, err := os.Readlink(next)
			if err != nil {
				return "", ErrOwnership
			}
			if filepath.IsAbs(target) {
				p = "/"
			}
			parts = append(strings.Split(target, "/"), parts...)
			continue
		}
		if !trustedDir(info, len(parts) == 0) {
			return "", ErrOwnership
		}
		p = next
	}
	if p == "/" {
		return "", ErrOwnership
	}
	return p, nil
}

// checkRoot verifies that an existing root (or its existing ancestors) still
// satisfy owner trust and have not been replaced by a symlink or foreign dir.
func checkRoot(path string) error {
	if !filepath.IsAbs(path) || path == "/" || filepath.Clean(path) != path {
		return ErrOwnership
	}
	p := "/"
	for part := range strings.SplitSeq(path[1:], "/") {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return ErrOwnership
		}
		if info.Mode()&os.ModeSymlink != 0 || !trustedDir(info, p == path) {
			return ErrOwnership
		}
	}
	return nil
}

func checkRegularOwned(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrOwnership
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return nil, ErrOwnership
	}
	return info, nil
}

// CheckDirOwned verifies path is an owner-trusted, non-symlink directory (or
// returns os.ErrNotExist if absent).
func CheckDirOwned(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !trustedDir(info, true) {
		return ErrOwnership
	}
	return nil
}

// ReadRegularFile reads a regular owner-owned file bounded to maxBytes without
// following symlinks.
func ReadRegularFile(path string, maxBytes int64) ([]byte, error) {
	info, err := checkRegularOwned(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		return nil, ErrOwnership
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(info, fi) || !fi.Mode().IsRegular() {
		return nil, ErrOwnership
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrOwnership
	}
	return data, nil
}
