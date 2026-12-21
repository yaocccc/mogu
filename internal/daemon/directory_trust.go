package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

// Rules name exact paths, not subtrees. Never use the command's cwd or
// resolve a client-provided target. Pin the live writer's directory as well:
// a replacement or retargeted symlink must not inherit a pending offer.
type trustDirectory struct {
	path string
	info os.FileInfo
}

func validTrustPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && dialogText(path) &&
		!strings.ContainsFunc(path, unicode.IsControl)
}

// Directory trust is a separate opt-in, not implied by approval support.
// Pass the registered driver so a wrapper cannot inherit it by embedding.
type directoryTrustDriver interface {
	SupportsDirectoryTrust(owner driver.Driver) bool
}

func (s *Server) supportsDirectoryTrust(instanceID string) bool {
	i, _ := s.backends.Lookup(instanceID)
	d, ok := i.Driver.(directoryTrustDriver)
	return ok && d.SupportsDirectoryTrust(i.Driver)
}

// Capture before opening the native process, then recheck on attachment.
func (s *Server) bindTrustDirectory(instanceID, path string) trustDirectory {
	if s.cfg.StateDir == "" || !s.supportsDirectoryTrust(instanceID) {
		return trustDirectory{}
	}
	return bindTrustDirectory(path)
}

func bindTrustDirectory(path string) trustDirectory {
	if validTrustPath(path) {
		real, err := filepath.EvalSymlinks(path)
		if err == nil && real == path {
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				return trustDirectory{path, info}
			}
		}
	}
	return trustDirectory{}
}

func (d trustDirectory) current() bool {
	return d.info != nil && os.SameFile(d.info, bindTrustDirectory(d.path).info)
}

func (d trustDirectory) trusted(stateDir string) bool {
	if stateDir == "" {
		return false
	}
	cfg, err := LoadConfig(stateDir)
	return err == nil && (cfg.TrustAll || slices.Contains(cfg.TrustedDirectories, d.path) && d.current())
}

// Add only the directory, preserving explicit empty lists, disabled backends,
// credentials and all other settings. Serialize read/modify/replace across
// daemons. Never write through an unreadable or invalid config.
func (d trustDirectory) save(stateDir string) error {
	if stateDir == "" || !d.current() {
		return errors.New("invalid trust directory")
	}
	path := filepath.Join(stateDir, proto.DaemonConfigFile)
	unlock, err := statefile.LockPreferences(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	data, err := readConfigData(path)
	if err != nil {
		return err
	}
	cfg, err := decodeConfig(path, data)
	if err != nil || slices.Contains(cfg.TrustedDirectories, d.path) {
		return err
	}
	dirs := append(cfg.TrustedDirectories, d.path)
	return writeConfigList(path, data, "trustedDirectories", dirs, func(check FileConfig) bool {
		return check.TrustAll == cfg.TrustAll && slices.Equal(check.TrustedDirectories, dirs) && d.current()
	})
}
