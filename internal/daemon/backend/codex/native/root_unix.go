//go:build unix

package native

import (
	"fmt"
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

// Resolve only owner-controlled aliases. Checking just EvalSymlinks' result
// would let a symlink in an untrusted directory select a different user's
// configured store, even if the final target were itself a trusted path.
func canonicalRoot(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", ErrOwnership
	}
	parts := strings.Split(path, "/")
	p := "/"
	for links := 0; len(parts) != 0; {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			p = filepath.Dir(p)
			continue
		}
		next := filepath.Join(p, part)
		i, err := os.Lstat(next)
		if err != nil {
			return "", ErrOwnership
		}
		if i.Mode()&os.ModeSymlink != 0 {
			links++
			st, ok := i.Sys().(*syscall.Stat_t)
			if !ok || links > 40 || st.Uid != 0 && int(st.Uid) != os.Geteuid() {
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
		if !trustedDir(i, false) {
			return "", ErrOwnership
		}
		p = next
	}
	return p, nil
}

func checkedRoot(path string) (os.FileInfo, string, error) {
	if !filepath.IsAbs(path) || path == "/" || filepath.Clean(path) != path {
		return nil, "", ErrOwnership
	}
	// Inspect ancestors as well: an owned private leaf is not sufficient when
	// another user can replace the directory entry naming it.
	p := "/"
	for part := range strings.SplitSeq(path[1:], "/") {
		p = filepath.Join(p, part)
		i, e := os.Lstat(p)
		if e != nil || !trustedDir(i, p == path) {
			return nil, "", ErrOwnership
		}
		if p == path {
			st := i.Sys().(*syscall.Stat_t)
			return i, fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
		}
	}
	return nil, "", ErrOwnership
}
