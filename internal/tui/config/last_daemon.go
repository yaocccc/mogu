package config

// LastDaemon returns a daemon identity, never a credential. An absent
// preference means local discovery; an invalid entry is not trusted.
func LastDaemon() (string, error) {
	return (Store{}).LastDaemon()
}

func (s Store) LastDaemon() (string, error) {
	var p struct{ LastDaemon string }
	if err := s.readPrefs(&p); err != nil {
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
	return (Store{}).SaveLastDaemon(address, local)
}

func (s Store) SaveLastDaemon(address string, local bool) error {
	key := DaemonAliasKey(address, local)
	if key == "" {
		return errDaemonURL
	}
	return s.editPreferences(func() error {
		if previous, err := s.LastDaemon(); err == nil && previous == key {
			return nil
		}
		return s.commit(map[string]any{"lastDaemon": key})
	})
}
