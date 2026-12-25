package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const Kind = "agy"

var (
	ErrOwnership    = errors.New("agy native storage ownership not verified")
	ErrDesktopStore = errors.New("antigravity desktop store is not supported")
)

// DefaultRoot returns the default Antigravity CLI data directory (~/.gemini/antigravity-cli).
func DefaultRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", ErrOwnership
	}
	return filepath.Join(home, ".gemini", "antigravity-cli"), nil
}

// ValidID checks whether id is a safe conversation identifier usable as a DB filename stem.
func ValidID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func checkDirOwned(path string) error {
	err := fsutil.CheckDirOwned(path)
	if errors.Is(err, fsutil.ErrUntrusted) {
		return ErrOwnership
	}
	return err
}

func checkRegularOwned(path string) (os.FileInfo, error) {
	info, err := fsutil.CheckRegularOwned(path)
	if errors.Is(err, fsutil.ErrUntrusted) {
		return nil, ErrOwnership
	}
	return info, err
}

// Scope pins one Antigravity CLI native storage root and derives its stable namespace.
type Scope struct {
	root string
	ns   string
}

// NewScope validates root (defaulting to ~/.gemini/antigravity-cli when empty),
// rejects the Desktop store (~/.gemini/antigravity), and pins its canonical path.
func NewScope(root string) (Scope, error) {
	if strings.TrimSpace(root) == "" {
		var err error
		root, err = DefaultRoot()
		if err != nil {
			return Scope{}, err
		}
	}
	if !filepath.IsAbs(root) || strings.ContainsRune(root, 0) {
		return Scope{}, ErrOwnership
	}
	real, err := fsutil.ResolveTrustedPath(root, true)
	if err != nil {
		return Scope{}, ErrOwnership
	}
	if filepath.Base(real) == "antigravity" {
		return Scope{}, ErrDesktopStore
	}
	return Scope{
		root: real,
		ns:   "agy:" + fsutil.DigestStrings("storage.v1", real),
	}, nil
}

func (s Scope) Root() string      { return s.root }
func (s Scope) Namespace() string { return s.ns }

func (s Scope) Verify() error {
	if s.root == "" || s.ns == "" {
		return ErrOwnership
	}
	if _, _, err := fsutil.CheckTrustedRoot(s.root, true); err != nil {
		return ErrOwnership
	}
	return nil
}

func (s Scope) keyUnchecked(id string) driver.NativeKey {
	return driver.NativeKey{Kind: Kind, Namespace: s.ns, ID: id}
}

func (s Scope) Key(id string) (driver.NativeKey, error) {
	if !ValidID(id) {
		return driver.NativeKey{}, ErrOwnership
	}
	if err := s.Verify(); err != nil {
		return driver.NativeKey{}, err
	}
	return s.keyUnchecked(id), nil
}

func (s Scope) Owns(k driver.NativeKey) bool {
	return k.Kind == Kind && k.Namespace == s.ns && k.Discriminator == "" && ValidID(k.ID)
}

func (s Scope) Check(k driver.NativeKey) error {
	if !s.Owns(k) {
		return ErrOwnership
	}
	return s.Verify()
}

func (s Scope) SummariesPath() string {
	return filepath.Join(s.root, "conversation_summaries.db")
}

func (s Scope) ConversationsDir() string {
	return filepath.Join(s.root, "conversations")
}

func (s Scope) ConversationPath(id string) string {
	return filepath.Join(s.root, "conversations", id+".db")
}
