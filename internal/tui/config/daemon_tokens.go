package config

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/statefile"
)

// Remembered daemon tokens live in their own file in the state directory,
// never in tui.json. They are keyed by the canonical endpoint
// (DaemonAliasKey) and saved after approval, never from startup flags.
// No error ever includes a token or the file content.

const daemonTokensFile = "daemon-tokens.json"

var (
	errDaemonTokensFile = errors.New(daemonTokensFile + " is unreadable or malformed")
	errDaemonTokensMode = errors.New(daemonTokensFile + " must be a regular file readable only by its owner (0600)")
)

// checkTokenFile refuses symbolic links, non-regular files and files any
// other user may access.
func checkTokenFile(info fs.FileInfo) error {
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errDaemonTokensMode
	}
	return nil
}

// readDaemonTokens returns the remembered tokens; a missing file is empty.
func (s Store) readDaemonTokens() (map[string]string, error) {
	path, err := s.clientPath(daemonTokensFile)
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
	d := json.NewDecoder(f)
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, errDaemonTokensFile
	}
	out := make(map[string]string)
	for d.More() {
		field, err := d.Token()
		k, ok := field.(string)
		if err != nil || !ok {
			return nil, errDaemonTokensFile
		}
		key := DaemonAliasKey(k, false)
		var v string
		if key == "" || out[key] != "" || d.Decode(&v) != nil || validDaemonToken(v) != nil {
			return nil, errDaemonTokensFile
		}
		out[key] = v
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil, errDaemonTokensFile
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errDaemonTokensFile
	}
	return out, nil
}

// writeDaemonTokens atomically replaces the file; an empty map removes it.
// The state directory is created or tightened to 0700.
func (s Store) writeDaemonTokens(tokens map[string]string) error {
	path, err := s.clientPath(daemonTokensFile)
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
	writer := statefile.WriteOptions{Pattern: daemonTokensFile + ".*", ExactMode: true, Sync: true}
	if err := writer.Write(path, append(data, '\n')); err != nil {
		// Preserve creation errors. Once opened, the file holds a credential.
		if e, ok := errors.AsType[*os.PathError](err); ok && (e.Op == "open" || e.Op == "createtemp") {
			return err
		}
		return errDaemonTokensFile
	}
	return nil
}

// SavedDaemonToken returns the token remembered for the endpoint of rawURL,
// or "" when none is remembered.
func SavedDaemonToken(rawURL string) (string, error) {
	return (Store{}).SavedDaemonToken(rawURL)
}

func (s Store) SavedDaemonToken(rawURL string) (string, error) {
	key := DaemonAliasKey(rawURL, false)
	if key == "" {
		return "", errDaemonURL
	}
	tokens, err := s.readDaemonTokens()
	if err != nil {
		return "", err
	}
	return tokens[key], nil
}

// commitWithToken updates just one endpoint (an empty token means forget).
// Keep the preferences lock through rollback to preserve concurrent edits.
func (s Store) commitWithToken(key, token string, prefs map[string]any) error {
	before, err := s.readDaemonTokens()
	if err != nil {
		return err
	}
	if before[key] == token {
		return s.commit(prefs)
	}
	after := maps.Clone(before)
	if token == "" {
		delete(after, key)
	} else {
		after[key] = token
	}
	if err := s.writeDaemonTokens(after); err != nil {
		return err
	}
	if err := s.commit(prefs); err != nil {
		if restoreErr := s.writeDaemonTokens(before); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return err
	}
	return nil
}
