//go:build unix

package native

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"golang.org/x/sys/unix"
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
	for _, part := range strings.Split(path[1:], "/") {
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

// Lease belongs to the calling adapter until the native writer has definitely
// exited. Its one-byte crash marker survives both flock release and restart.
type Lease struct {
	mu    sync.Mutex
	f     *os.File
	scope Scope
	key   driver.NativeKey
	path  string
	idle  bool // observation only; never leaves a writer crash marker
}

func registry() (string, error) {
	home, e := os.UserHomeDir()
	if e != nil || !filepath.IsAbs(home) {
		return "", ErrOwnership
	}
	home, e = canonicalRoot(home)
	if e != nil {
		return "", ErrOwnership
	}
	if _, _, e = checkedRoot(home); e != nil {
		return "", e
	}
	p := home
	for _, d := range []string{".config", "mogu", "locks", "codex"} {
		p = filepath.Join(p, d)
		if e = os.Mkdir(p, 0700); e != nil && !errors.Is(e, os.ErrExist) {
			return "", e
		}
		i, e := os.Lstat(p)
		if e != nil || !trustedDir(i, true) || d != ".config" && i.Mode().Perm() != 0700 {
			return "", ErrOwnership
		}
	}
	return p, nil
}
func checkFile(f *os.File, path string) error {
	a, e := f.Stat()
	if e != nil {
		return e
	}
	b, e := os.Lstat(path)
	if e != nil || !os.SameFile(a, b) {
		return ErrOwnership
	}
	st, ok := a.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || st.Nlink != 1 || !a.Mode().IsRegular() || a.Mode().Perm() != 0600 {
		return ErrOwnership
	}
	return nil
}
func (s Scope) Acquire(k driver.NativeKey) (*Lease, error) {
	return s.acquire(k, false, (*Lease).check)
}

// AcquireIdle takes the same exclusive lock and rejects any writer crash
// marker, but never sets one: a crashed observer cannot have an orphan writer.
func (s Scope) AcquireIdle(k driver.NativeKey) (*Lease, error) {
	return s.acquire(k, true, (*Lease).check)
}

func (s Scope) acquire(k driver.NativeKey, idle bool, verify func(*Lease) error) (_ *Lease, err error) {
	if e := s.Check(k); e != nil {
		return nil, e
	}
	dir, e := registry()
	if e != nil {
		return nil, e
	}
	st := s.dir.Sys().(*syscall.Stat_t)
	p := filepath.Join(dir, digest("writer.v1", fmt.Sprintf("%d:%d", st.Dev, st.Ino), k.ID)+".lock") // deliberately NOT per instance or per claimed account
	fd, e := unix.Open(p, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), p)
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	if e = checkFile(f, p); e != nil {
		return nil, e
	}
	if e = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); errors.Is(e, unix.EWOULDBLOCK) || errors.Is(e, unix.EAGAIN) {
		return nil, driver.ErrBusy
	} else if e != nil {
		return nil, e
	}
	if e = checkFile(f, p); e != nil {
		return nil, e
	}
	i, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if i.Size() != 0 {
		return nil, ErrOwnership
	}
	if !idle {
		// Still under this flock, and the empty file above proves that no
		// prior writer owned this marker. No Lease has escaped on error.
		defer func() {
			if !ok {
				err = errors.Join(err, f.Truncate(0), f.Sync())
			}
		}()
		if _, e = f.WriteAt([]byte{1}, 0); e != nil {
			return nil, e
		}
		if e = f.Sync(); e != nil {
			return nil, e
		}
		d, e := os.Open(dir)
		if e != nil {
			return nil, e
		}
		e = d.Sync()
		d.Close()
		if e != nil {
			return nil, e
		}
	}
	l := &Lease{f: f, path: p, scope: s, key: k, idle: idle}
	if e = verify(l); e != nil {
		return nil, e
	}
	ok = true
	return l, nil
}
func (l *Lease) check() error {
	if l.f == nil {
		return driver.ErrClosed
	}
	if e := l.scope.Check(l.key); e != nil {
		return e
	}
	if _, _, e := checkedRoot(filepath.Dir(l.path)); e != nil {
		return e
	}
	if e := checkFile(l.f, l.path); e != nil {
		return e
	}
	var b [2]byte
	n, e := l.f.ReadAt(b[:], 0)
	if l.idle && e == io.EOF && n == 0 {
		return nil
	}
	if l.idle || e != io.EOF || n != 1 || b[0] != 1 {
		return ErrOwnership
	}
	return nil
}

// Check revalidates native storage and the live lock inode before use.
func (l *Lease) Check() error { l.mu.Lock(); defer l.mu.Unlock(); return l.check() }

// Close must only be called after positive proof that the writer cannot issue
// further native writes. On uncertain cleanup retain the lease, do not defer Close.
func (l *Lease) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	if l.idle {
		e := l.f.Close()
		l.f = nil
		return e
	}
	if e := l.check(); e != nil {
		return e
	}
	if e := l.f.Truncate(0); e != nil {
		return e
	}
	if e := l.f.Sync(); e != nil {
		return e
	}
	e := l.f.Close()
	l.f = nil
	return e
}
