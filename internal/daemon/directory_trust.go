package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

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

// Capture before opening the native process, then recheck on attachment.
func (s *Server) bindTrustDirectory(kind, path string) trustDirectory {
	if kind != "codex" || s.cfg.StateDir == "" {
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
	unlock, err := lockProjects(path + ".lock")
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
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	key := "trustedDirectories"
	for k := range fields {
		if strings.EqualFold(k, key) {
			key = k
			break
		}
	}
	cfg.TrustedDirectories = append(cfg.TrustedDirectories, d.path)
	fields[key], err = json.Marshal(cfg.TrustedDirectories)
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if len(out) > maxConfigBytes {
		return errors.New("updated mogud.json exceeds 64 KiB")
	}
	if check, err := decodeConfig(path, out); err != nil || check.TrustAll != cfg.TrustAll || !slices.Equal(check.TrustedDirectories, cfg.TrustedDirectories) {
		return errors.New("updated trust configuration is invalid")
	}
	if now, err := readConfigData(path); err != nil || !bytes.Equal(data, now) || !d.current() {
		return errors.New("configuration or directory changed")
	}
	return statefile.WriteOptions{Pattern: ".mogud-*.json"}.Write(path, out)
}
