// Package native authenticates and projects Codex thread/read results. It does
// not start Codex, read rollout paths or grant permission to send a turn.
package native

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

var ErrOwnership = errors.New("codex native ownership not verified")

// ValidToken checks that s is a bounded, valid UTF-8, control-free identifier.
func ValidToken(s string) bool {
	return s != "" && len(s) <= 1024 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}
func digest(parts ...string) string { return fsutil.DigestStrings(parts...) }

// Scope binds an explicitly configured storage directory and, when available,
// a trusted native account scope. Never take these values from a wire client.
type Scope struct {
	root, ns string
	dir      os.FileInfo
}

func NewScope(root, account string) (Scope, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) == string(filepath.Separator) || account != "" && !ValidToken(account) {
		return Scope{}, ErrOwnership
	}
	real, e := fsutil.ResolveTrustedPath(root, false)
	if e != nil {
		return Scope{}, ErrOwnership
	}
	d, identity, e := fsutil.CheckTrustedRoot(real, false)
	if e != nil {
		return Scope{}, ErrOwnership
	}
	return Scope{real, "cx:" + digest("storage.v1", identity, account), d}, nil
}

// Root is the pinned canonical CODEX_HOME for this scope's child processes.
func (s Scope) Root() string      { return s.root }
func (s Scope) Namespace() string { return s.ns }
func (s Scope) Key(thread string) (driver.NativeKey, error) {
	if s.dir == nil || !ValidToken(thread) {
		return driver.NativeKey{}, ErrOwnership
	}
	d, _, e := fsutil.CheckTrustedRoot(s.root, false)
	if e != nil || !os.SameFile(d, s.dir) {
		return driver.NativeKey{}, ErrOwnership
	}
	return driver.NativeKey{Kind: "codex", Namespace: s.ns, ID: thread}, nil
}
func (s Scope) Check(k driver.NativeKey) error {
	expected, e := s.Key(k.ID)
	if e != nil || k != expected {
		return ErrOwnership
	}
	return nil
}

// Cursor is an opaque ID for a real native thread/turn/item tuple (including
// storage scope). A turn/start reply alone does not prove such an item exists.
func Cursor(k driver.NativeKey, turn, item string) (string, error) {
	if k.Kind != "codex" || k.Namespace == "" || !ValidToken(k.ID) || !ValidToken(turn) || !ValidToken(item) || k.Discriminator != "" {
		return "", ErrOwnership
	}
	return digest("item.v1", k.Namespace, k.ID, turn, item), nil
}
