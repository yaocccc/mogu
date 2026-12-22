package session

import (
	"errors"
	"os"
	"path/filepath"
)

// SameFileVersion compares file identity, size and modification time.
// Check path safety and link count separately when opening a native file.
func SameFileVersion(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// RegularSessionPath checks the file and each path component without following symlinks.
// The owning backend validates the native file format and name.
func RegularSessionPath(path string) (os.FileInfo, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("select an absolute session file")
	}
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("session mutations do not follow symlinks")
		}
		if p == filepath.Clean(path) && !info.Mode().IsRegular() {
			return nil, errors.New("session is not a regular file")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return os.Lstat(path)
}

// MutationIdentity is the on-disk file the user selected, captured before the
// confirmation is shown. The zero value never matches a file.
type MutationIdentity struct {
	path string
	info os.FileInfo
}

// CaptureMutationIdentity records which regular, non-symlinked file currently
// occupies path. It reads only metadata and is safe to call when the selection
// is made; the backend validates the content before mutation.
func CaptureMutationIdentity(path string) (MutationIdentity, error) {
	info, err := RegularSessionPath(path)
	if err != nil {
		return MutationIdentity{}, err
	}
	return MutationIdentity{path: path, info: info}, nil
}

// SelectedMutationIdentity binds a mutation to a file an owner already holds
// open (e.g. the history a daemon handle shows), instead of whatever occupies
// the path when the mutation is requested. info must come from Lstat.
func SelectedMutationIdentity(path string, info os.FileInfo) MutationIdentity {
	return MutationIdentity{path: path, info: info}
}

// Matches allows the original inode to grow, but not to shrink.
func (m MutationIdentity) Matches(info os.FileInfo) bool {
	return m.info != nil && info != nil && os.SameFile(m.info, info) && info.Size() >= m.info.Size()
}

// CapturedFor checks the exact path selected before a mutation.
func (m MutationIdentity) CapturedFor(path string) bool { return m.info != nil && m.path == path }

// FileMutation is a backend-validated selection. Implementations must
// recheck the selected file and its contents immediately before changing it.
type FileMutation interface {
	Rename(name string) error
	Delete() error
}
