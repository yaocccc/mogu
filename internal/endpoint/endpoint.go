// Package endpoint locates the daemon's private state directory and reads or
// writes its discovery record. It is shared by the daemon and local clients.
package endpoint

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/proto"
)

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
	data, err := os.ReadFile(filepath.Join(stateDir, proto.EndpointFile))
	if errors.Is(err, os.ErrNotExist) {
		return e, ErrNotRunning
	}
	if err != nil {
		return e, err
	}
	if err = json.Unmarshal(data, &e); err != nil {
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

// URLs returns every TCP listen address of the record: URLs, or URL alone
// for records written by older daemons. Empty entries are dropped.
func URLs(e proto.Endpoint) []string {
	var out []string
	for _, u := range e.URLs {
		if u != "" {
			out = append(out, u)
		}
	}
	if len(out) == 0 && e.URL != "" {
		out = []string{e.URL}
	}
	return out
}

// Write atomically publishes the discovery record with owner-only access.
func Write(stateDir string, e proto.Endpoint) error {
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(stateDir, proto.EndpointFile)
	tmp, err := os.CreateTemp(stateDir, proto.EndpointFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(append(data, '\n'))
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Remove withdraws the record only if it still belongs to pid, so a daemon
// that lost a restart race never deletes its successor's record.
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
