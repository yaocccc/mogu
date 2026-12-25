// Package endpoint locates the daemon's private state directory and reads or
// writes its discovery record. It is shared by the daemon and local clients.
package endpoint

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

const maxEndpointBytes = 64 << 10

func privateMode(mode os.FileMode) bool {
	return runtime.GOOS == "windows" || mode.Perm()&0077 == 0
}

// ErrNotRunning means no discovery record exists: the daemon was never
// started, or it exited cleanly.
var ErrNotRunning = errors.New("mogud is not running")

// StateDir returns the private state directory without creating it:
// MOGU_STATE_DIR when set, otherwise ~/.config/mogu.
func StateDir() (string, error) {
	if dir := os.Getenv(proto.EnvStateDir); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "mogu"), nil
}

// Read loads the discovery record. A stale record (daemon crashed) is
// returned as-is; the caller finds out when the connection is refused.
func Read(stateDir string) (proto.Endpoint, error) {
	var e proto.Endpoint
	err := statefile.ReadJSON(filepath.Join(stateDir, proto.EndpointFile), maxEndpointBytes, privateMode, &e)
	if errors.Is(err, os.ErrNotExist) {
		return e, ErrNotRunning
	}
	if err != nil {
		return e, err
	}
	if all := URLs(e); e.URL == "" && len(all) > 0 {
		e.URL = all[0]
	}
	if e.URL == "" {
		return e, ErrNotRunning
	}
	return e, nil
}

// URLs returns the advertised listeners in order, dropping empty entries.
func URLs(e proto.Endpoint) []string {
	var out []string
	for _, u := range e.URLs {
		if u != "" {
			out = append(out, u)
		}
	}
	return out
}

// Write atomically publishes the discovery record with owner-only access.
func Write(stateDir string, e proto.Endpoint) error {
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return err
	}
	w := statefile.WriteOptions{Pattern: proto.EndpointFile + ".*", ExactMode: true}
	return w.WriteJSON(filepath.Join(stateDir, proto.EndpointFile), maxEndpointBytes, e)
}

// Remove withdraws the record only if it still belongs to pid. The daemon
// holds daemon.lock across publication, this check and removal.
func Remove(stateDir string, pid int) error {
	e, err := Read(stateDir)
	if err != nil {
		if errors.Is(err, ErrNotRunning) {
			return nil
		}
		return err
	}
	if e.PID != pid {
		return nil
	}
	return os.Remove(filepath.Join(stateDir, proto.EndpointFile))
}
