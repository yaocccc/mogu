//go:build unix

package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// TrustedDir reports whether info describes a directory safe to traverse (or,
// when leaf is true, safe to own as a private storage root).
func TrustedDir(info os.FileInfo, leaf bool) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() {
		return false
	}
	owned := int(st.Uid) == os.Geteuid()
	if leaf {
		return owned && info.Mode().Perm()&0022 == 0
	}
	return (owned || st.Uid == 0) && info.Mode().Perm()&0022 == 0 || st.Uid == 0 && info.Mode()&os.ModeSticky != 0
}

func hasPathComponent(parts []string) bool {
	for _, part := range parts {
		if part != "" && part != "." {
			return true
		}
	}
	return false
}

// ResolveTrustedPath resolves symlinks only through owner- or root-controlled
// directories. When allowMissing is true, not-yet-created suffix components are
// joined after verifying the deepest existing ancestor is trusted.
func ResolveTrustedPath(path string, allowMissing bool) (string, error) {
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return "", ErrUntrusted
	}
	parts := strings.Split(path, "/")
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
				return "", ErrUntrusted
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
			if allowMissing && os.IsNotExist(err) {
				parent, perr := os.Lstat(p)
				if perr != nil || !TrustedDir(parent, false) {
					return "", ErrUntrusted
				}
				missing = true
				p = next
				continue
			}
			return "", ErrUntrusted
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links++
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok || links > 40 || (st.Uid != 0 && int(st.Uid) != os.Geteuid()) {
				return "", ErrUntrusted
			}
			target, err := os.Readlink(next)
			if err != nil {
				return "", ErrUntrusted
			}
			if filepath.IsAbs(target) {
				p = "/"
			}
			parts = append(strings.Split(target, "/"), parts...)
			continue
		}
		if !TrustedDir(info, !hasPathComponent(parts)) {
			return "", ErrUntrusted
		}
		p = next
	}
	if p == "/" {
		return "", ErrUntrusted
	}
	if !missing {
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !TrustedDir(info, true) {
			return "", ErrUntrusted
		}
	}
	return p, nil
}

// CheckTrustedRoot verifies that a canonical absolute path and every existing
// ancestor satisfy owner trust with no symlinks. When the leaf exists, it
// returns its FileInfo and "dev:ino" identity; when allowMissing is true and a
// suffix does not exist yet, it returns (nil, "", nil).
func CheckTrustedRoot(path string, allowMissing bool) (os.FileInfo, string, error) {
	if !filepath.IsAbs(path) || path == "/" || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return nil, "", ErrUntrusted
	}
	p := "/"
	for part := range strings.SplitSeq(path[1:], "/") {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if err != nil {
			if allowMissing && os.IsNotExist(err) {
				return nil, "", nil
			}
			return nil, "", ErrUntrusted
		}
		if info.Mode()&os.ModeSymlink != 0 || !TrustedDir(info, p == path) {
			return nil, "", ErrUntrusted
		}
		if p == path {
			st := info.Sys().(*syscall.Stat_t)
			return info, fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
		}
	}
	return nil, "", ErrUntrusted
}

// CheckDirOwned verifies path is an owner-trusted, non-symlink directory,
// returning underlying os.Lstat errors (such as os.ErrNotExist) when absent.
func CheckDirOwned(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !TrustedDir(info, true) {
		return ErrUntrusted
	}
	return nil
}

// RequireOwned verifies that info is owned by the current effective user.
func RequireOwned(info os.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return ErrUntrusted
	}
	return nil
}

// CheckRegularOwned verifies path is a non-symlink regular file owned by the
// current effective user, returning os.Lstat errors when absent.
func CheckRegularOwned(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || RequireOwned(info) != nil {
		return nil, ErrUntrusted
	}
	return info, nil
}
