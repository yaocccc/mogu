package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/endpoint"
)

// Remembered daemon tokens live in their own file in the state directory,
// never in tui.json. They are keyed by the canonical endpoint
// (DaemonAliasKey), only written when the user asked to remember a token,
// and no error ever includes a token or the file content.

const daemonTokensFile = "daemon-tokens.json"

var (
	errDaemonTokensFile = errors.New(daemonTokensFile + " is unreadable or malformed")
	errDaemonTokensMode = errors.New(daemonTokensFile + " must be a regular file readable only by its owner (0600)")
)

func daemonTokensPath() (string, error) {
	dir, err := endpoint.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, daemonTokensFile), nil
}

// checkTokenFile refuses symbolic links, non-regular files and files any
// other user may access.
func checkTokenFile(info fs.FileInfo) error {
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errDaemonTokensMode
	}
	return nil
}

// readDaemonTokens returns the remembered tokens; a missing file is empty.
func readDaemonTokens() (map[string]string, error) {
	path, err := daemonTokensPath()
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, errDaemonTokensFile
	}
	if err = checkTokenFile(info); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errDaemonTokensFile
	}
	defer f.Close()
	// The opened file must be the one checked above (no swap to a link).
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, errDaemonTokensFile
	}
	var saved map[string]string
	if json.NewDecoder(f).Decode(&saved) != nil {
		return nil, errDaemonTokensFile
	}
	out := make(map[string]string, len(saved))
	for k, v := range saved {
		key := DaemonAliasKey(k, false)
		if key == "" || validDaemonToken(v) != nil {
			return nil, errDaemonTokensFile
		}
		out[key] = v
	}
	return out, nil
}

// writeDaemonTokens atomically replaces the file; an empty map removes it.
// The state directory is created or tightened to 0700.
func writeDaemonTokens(tokens map[string]string) error {
	path, err := daemonTokensPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return errDaemonTokensFile
	} else if info.Mode().Perm() != 0o700 {
		if err = os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	if info, err := os.Lstat(path); err == nil {
		if err = checkTokenFile(info); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errDaemonTokensFile
	}
	if len(tokens) == 0 {
		if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errDaemonTokensFile
		}
		return nil
	}
	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return errDaemonTokensFile
	}
	tmp, err := os.CreateTemp(dir, daemonTokensFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0o600); err == nil {
		if _, err = tmp.Write(append(data, '\n')); err == nil {
			err = tmp.Sync()
		}
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errDaemonTokensFile
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return errDaemonTokensFile
	}
	return nil
}

// SavedDaemonToken returns the token remembered for the endpoint of rawURL,
// or "" when none is remembered.
func SavedDaemonToken(rawURL string) (string, error) {
	key := DaemonAliasKey(rawURL, false)
	if key == "" {
		return "", errDaemonURL
	}
	tokens, err := readDaemonTokens()
	if err != nil {
		return "", err
	}
	return tokens[key], nil
}

// commitPrefs is savePrefs; tests replace it to simulate a failed write.
var commitPrefs = savePrefs

// commitWithTokens writes the token map (when changed) and then the tui.json
// keys. If tui.json cannot be written the previous tokens are restored, so a
// new token is never left on disk for a daemon that was not saved.
func commitWithTokens(before, after map[string]string, prefs map[string]any) error {
	changed := len(before) != len(after)
	for k, v := range after {
		changed = changed || before[k] != v
	}
	if changed {
		if err := writeDaemonTokens(after); err != nil {
			return err
		}
	}
	if err := commitPrefs(prefs); err != nil {
		if changed {
			if restoreErr := writeDaemonTokens(before); restoreErr != nil {
				return errors.Join(err, restoreErr)
			}
		}
		return err
	}
	return nil
}
