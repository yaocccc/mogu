package daemon

import (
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
// a replacement or retargeted symlink must not inherit a directory grant.
type trustDirectory struct {
	path  string
	info  os.FileInfo
	scope string // backend kind scope under backendTrust[scope]
}

var trustScopeID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

func validTrustScope(scope string) bool { return trustScopeID.MatchString(scope) }

func validTrustPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && dialogText(path) &&
		!strings.ContainsFunc(path, unicode.IsControl)
}

// scopedDirectoryTrustDriver opts a registered backend into Mogu approval
// trust under mogud.json's global trustAll/trustedDirectories (highest
// precedence), backendTrust[<scope>], and in-memory per-session trust.
// Pass the registered driver so a wrapper cannot inherit or alter the scope
// by embedding.
type scopedDirectoryTrustDriver interface {
	DirectoryTrustScope(owner driver.Driver) string
}

func (s *Server) directoryTrustScope(instanceID string) (string, bool) {
	if s == nil || s.backends == nil {
		return "", false
	}
	i, ok := s.backends.Lookup(instanceID)
	if !ok || i.Driver == nil {
		return "", false
	}
	d, ok := i.Driver.(scopedDirectoryTrustDriver)
	if !ok {
		return "", false
	}
	scope := d.DirectoryTrustScope(i.Driver)
	if scope == "" || scope != i.Kind || !validTrustScope(scope) {
		return "", false
	}
	return scope, true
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

// Precedence:
//  1. Global trustAll (highest; covers every opted-in backend even without a pinned cwd)
//  2. Global trustedDirectories (exact canonical cwd; covers every opted-in backend)
//  3. Backend-level backendTrust[scope].trustAll (even without a pinned cwd)
//  4. Backend-level backendTrust[scope].trustedDirectories (exact canonical cwd)
func (d trustDirectory) trustedFor(stateDir, scope string) bool {
	if stateDir == "" || !validTrustScope(scope) {
		return false
	}
	cfg, err := LoadConfig(stateDir)
	if err != nil {
		return false
	}
	if cfg.TrustAll {
		return true
	}
	dirCurrent := d.scope == scope && d.path != "" && d.current()
	if dirCurrent && slices.Contains(cfg.TrustedDirectories, d.path) {
		return true
	}
	bt := cfg.BackendTrust[scope]
	if bt.TrustAll {
		return true
	}
	return dirCurrent && slices.Contains(bt.TrustedDirectories, d.path)
}
