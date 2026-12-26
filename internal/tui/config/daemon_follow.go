package config

import (
	"errors"
	"slices"
)

const daemonFollowKey = "daemonFollowAtStartup"

var errDaemonFollow = errors.New("tui.json: daemonFollowAtStartup must be a list of daemon addresses or local")

// DaemonFollowAtStartup returns only endpoint identities. The caller must
// still resolve each remote against its current bookmark and saved pairing.
func (a Preferences) DaemonFollowAtStartup() ([]string, error) {
	if a.err != nil {
		return nil, prefError(a.err)
	}
	p := a.raw.DaemonFollowAtStartup
	if p.err != nil {
		return nil, errDaemonFollow
	}
	seen := make(map[string]bool, len(p.value))
	keys := make([]string, 0, len(p.value))
	for _, raw := range p.value {
		key := canonicalAliasKey(raw)
		if key == "" {
			return nil, errDaemonFollow
		}
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// SetDaemonFollowAtStartup changes one preference without creating a
// bookmark or saving a credential from the foreground connection.
func SetDaemonFollowAtStartup(key string, enabled bool) error {
	return (Store{}).SetDaemonFollowAtStartup(key, enabled)
}

func (s Store) SetDaemonFollowAtStartup(key string, enabled bool) error {
	key = canonicalAliasKey(key)
	if key == "" {
		return errDaemonURL
	}
	return s.editPreferences(func() error {
		p := s.ReadPreferences()
		keys, err := p.DaemonFollowAtStartup()
		if err != nil || slices.Contains(keys, key) == enabled {
			return err
		}
		if enabled && key != LocalDaemonAliasKey {
			saved, err := p.DaemonBookmarks()
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(saved, func(u string) bool { return DaemonAliasKey(u, false) == key }) {
				return errDaemonURL
			}
			token, err := s.SavedDaemonToken(key)
			if err != nil || token == "" {
				return errors.New("a remembered device pairing is required")
			}
		}
		if enabled {
			keys = append(keys, key)
		} else {
			keys = slices.DeleteFunc(keys, func(k string) bool { return k == key })
		}
		return s.commit(map[string]any{daemonFollowKey: keys})
	})
}

// Removing the last bookmark or forgetting its token also removes the
// opt-in in the same preferences commit. Re-pairing later starts off.
func (a Preferences) forgetFollow(key string, updates map[string]any) error {
	keys, err := a.DaemonFollowAtStartup()
	if err != nil {
		return err
	}
	if i := slices.Index(keys, key); i >= 0 {
		updates[daemonFollowKey] = slices.Delete(keys, i, i+1)
	}
	return nil
}
