package daemon

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Rules name exact paths, not subtrees. Never use the command's cwd or
// resolve a client-provided target. Pin the live writer's directory as well:
// a replacement or retargeted symlink must not inherit a pending offer.
type trustDirectory struct {
	path  string
	info  os.FileInfo
	scope string // empty = top-level trustedDirectories/trustAll; non-empty = backendTrust[scope]
}

var trustScopeID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

func validTrustScope(scope string) bool { return trustScopeID.MatchString(scope) }

func validTrustPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && dialogText(path) &&
		!strings.ContainsFunc(path, unicode.IsControl)
}

// Directory trust is a separate opt-in, not implied by approval support.
// Pass the registered driver so a wrapper cannot inherit it by embedding.
type directoryTrustDriver interface {
	SupportsDirectoryTrust(owner driver.Driver) bool
}

// scopedDirectoryTrustDriver isolates a backend's trust entries under
// mogud.json's backendTrust[<scope>] instead of sharing top-level
// trustedDirectories / trustAll. Pass the registered driver so a wrapper
// cannot inherit or alter the scope by embedding.
type scopedDirectoryTrustDriver interface {
	DirectoryTrustScope(owner driver.Driver) string
}

func (s *Server) directoryTrustScope(instanceID string) (string, bool) {
	i, ok := s.backends.Lookup(instanceID)
	if !ok || i.Driver == nil {
		return "", false
	}
	if d, ok := i.Driver.(scopedDirectoryTrustDriver); ok {
		scope := d.DirectoryTrustScope(i.Driver)
		if scope == "" || scope != i.Kind || !validTrustScope(scope) {
			return "", false
		}
		return scope, true
	}
	d, ok := i.Driver.(directoryTrustDriver)
	return "", ok && d.SupportsDirectoryTrust(i.Driver)
}

// Capture before opening the native process, then recheck on attachment.
func (s *Server) bindTrustDirectory(instanceID, path string) trustDirectory {
	if s.cfg.StateDir == "" {
		return trustDirectory{}
	}
	scope, ok := s.directoryTrustScope(instanceID)
	if !ok {
		return trustDirectory{}
	}
	d := bindTrustDirectory(path)
	if d.info != nil {
		d.scope = scope
	}
	return d
}

func bindTrustDirectory(path string) trustDirectory {
	if validTrustPath(path) {
		real, err := filepath.EvalSymlinks(path)
		if err == nil && real == path {
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				return trustDirectory{path: path, info: info}
			}
		}
	}
	return trustDirectory{}
}

func (d trustDirectory) current() bool {
	return d.info != nil && os.SameFile(d.info, bindTrustDirectory(d.path).info)
}

func (d trustDirectory) trusted(stateDir string) bool {
	return d.trustedFor(stateDir, d.scope)
}

func (d trustDirectory) trustedFor(stateDir, scope string) bool {
	if stateDir == "" {
		return false
	}
	cfg, err := LoadConfig(stateDir)
	if err != nil {
		return false
	}
	trustAll, dirs := cfg.TrustAll, cfg.TrustedDirectories
	if scope != "" {
		bt := cfg.BackendTrust[scope]
		trustAll, dirs = bt.TrustAll, bt.TrustedDirectories
	}
	return trustAll || d.scope == scope && slices.Contains(dirs, d.path) && d.current()
}

func equalBackendTrust(a, b map[string]BackendTrustConfig) bool {
	return maps.EqualFunc(a, b, func(x, y BackendTrustConfig) bool {
		return x.TrustAll == y.TrustAll && slices.Equal(x.TrustedDirectories, y.TrustedDirectories)
	})
}

// Add only the directory for this trust scope, preserving explicit empty lists,
// disabled backends, other scopes, credentials and all other settings. Serialize
// read/modify/replace across daemons. Never write through an unreadable or
// invalid config.
func (d trustDirectory) save(stateDir string) error {
	if stateDir == "" || !d.current() || (d.scope != "" && !validTrustScope(d.scope)) {
		return errors.New("invalid trust directory")
	}
	return withLockedConfig(stateDir, func(path string, data []byte, cfg FileConfig) error {
		key := "trustedDirectories"
		wantDirs := cfg.TrustedDirectories
		wantScoped := cfg.BackendTrust
		var val any
		if d.scope == "" {
			if slices.Contains(cfg.TrustedDirectories, d.path) {
				return nil
			}
			wantDirs = append(slices.Clone(cfg.TrustedDirectories), d.path)
			val = wantDirs
		} else {
			prev := cfg.BackendTrust[d.scope]
			if slices.Contains(prev.TrustedDirectories, d.path) {
				return nil
			}
			key = "backendTrust"
			wantScoped = maps.Clone(cfg.BackendTrust)
			if wantScoped == nil {
				wantScoped = map[string]BackendTrustConfig{}
			}
			prev.TrustedDirectories = append(slices.Clone(prev.TrustedDirectories), d.path)
			wantScoped[d.scope] = prev
			val = wantScoped
		}
		return writeConfigField(path, data, key, val, func(check FileConfig) bool {
			return check.TrustAll == cfg.TrustAll && slices.Equal(check.TrustedDirectories, wantDirs) &&
				equalBackendTrust(check.BackendTrust, wantScoped) && d.current()
		})
	})
}
