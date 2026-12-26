//go:build unix

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const previewSupported = true

// Keep the requested components intact for the file walk. Only the display
// path returned to the client is normalized relative to the session cwd.
func previewPath(cwd, name string) string {
	if !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd || name == "" || len(name) > 4096 {
		return ""
	}
	// U+FFFD also covers invalid names repaired by encoding/json.
	for _, path := range []string{cwd, name} {
		if !utf8.ValidString(path) || strings.ContainsAny(path, "\\\uFFFD") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
			return ""
		}
	}
	if filepath.IsAbs(name) {
		return name
	}
	return cwd + "/" + name
}

// Pin each directory without following symlinks. Walk .. against the open
// directory instead of cleaning away an unchecked component before it.
func openPreview(path string) (*os.File, int64) {
	const flags = unix.O_NOFOLLOW | unix.O_CLOEXEC
	const dirFlags = previewDirAccess | unix.O_DIRECTORY | flags
	fd, err := unix.Open("/", dirFlags, 0)
	if err != nil {
		return nil, 0
	}
	defer func() { unix.Close(fd) }()
	dir, name := filepath.Split(path)
	for part := range strings.SplitSeq(dir, "/") {
		if part == "" || part == "." {
			continue
		}
		next, err := unix.Openat(fd, part, dirFlags, 0)
		if err != nil {
			return nil, 0
		}
		unix.Close(fd)
		fd = next
	}
	var before, opened unix.Stat_t
	if err := unix.Fstatat(fd, name, &before, unix.AT_SYMLINK_NOFOLLOW); err != nil || !previewRegular(&before) {
		return nil, 0
	}
	file, err := unix.Openat(fd, name, flags|unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0
	}
	if err := unix.Fstat(file, &opened); err != nil || !previewRegular(&opened) || before.Dev != opened.Dev || before.Ino != opened.Ino {
		unix.Close(file)
		return nil, 0
	}
	return os.NewFile(uintptr(file), path), opened.Size
}

func previewRegular(st *unix.Stat_t) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Nlink == 1
}
