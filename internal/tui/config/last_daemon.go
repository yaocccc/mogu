package config

import (
	"encoding/json"
	"errors"
	"os"
)

// LastDaemon returns a daemon identity, never a credential. An absent
// preference means local discovery; an invalid entry is not trusted.
func LastDaemon() (string, error) {
	path, err := prefsPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var p struct{ LastDaemon string }
	if err := json.Unmarshal(data, &p); err != nil {
		return "", err
	}
	if p.LastDaemon == "" {
		return "", nil
	}
	if key := canonicalAliasKey(p.LastDaemon); key != "" {
		return key, nil
	}
	return "", errDaemonURL
}

// SaveLastDaemon records the successful connection (the private local socket
// has a stable identity even when the daemon's listener or port changes).
func SaveLastDaemon(address string, local bool) error {
	key := DaemonAliasKey(address, local)
	if key == "" {
		return errDaemonURL
	}
	if previous, err := LastDaemon(); err == nil && previous == key {
		return nil
	}
	return savePref("lastDaemon", key)
}
