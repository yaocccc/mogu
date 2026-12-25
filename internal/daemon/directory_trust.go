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
	if scope == "" {
		return cfg.TrustAll || slices.Contains(cfg.TrustedDirectories, d.path) && d.current()
	}
	bt, ok := cfg.BackendTrust[scope]
	if !ok {
		return false
	}
	return bt.TrustAll || slices.Contains(bt.TrustedDirectories, d.path) && d.current() && d.scope == scope
}

func equalBackendTrust(a, b map[string]BackendTrustConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va.TrustAll != vb.TrustAll || !slices.Equal(va.TrustedDirectories, vb.TrustedDirectories) {
			return false
		}
	}
	return true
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
		if d.scope == "" {
			if slices.Contains(cfg.TrustedDirectories, d.path) {
				return nil
			}
			dirs := append(slices.Clone(cfg.TrustedDirectories), d.path)
			return writeConfigField(path, data, "trustedDirectories", dirs, func(check FileConfig) bool {
				return check.TrustAll == cfg.TrustAll && slices.Equal(check.TrustedDirectories, dirs) &&
					equalBackendTrust(check.BackendTrust, cfg.BackendTrust) && d.current()
			})
		}
		prev := cfg.BackendTrust[d.scope]
		if slices.Contains(prev.TrustedDirectories, d.path) {
			return nil
		}
		dirs := append(slices.Clone(prev.TrustedDirectories), d.path)
		updated := maps.Clone(cfg.BackendTrust)
		if updated == nil {
			updated = map[string]BackendTrustConfig{}
		}
		prev.TrustedDirectories = dirs
		updated[d.scope] = prev
		return writeConfigField(path, data, "backendTrust", updated, func(check FileConfig) bool {
			return check.TrustAll == cfg.TrustAll && slices.Equal(check.TrustedDirectories, cfg.TrustedDirectories) &&
				equalBackendTrust(check.BackendTrust, updated) && d.current()
		})
	})
}
