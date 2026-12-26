package config

import (
	"errors"
	"slices"
)

// A verified daemon profile is what the "Add daemon" form saves after the
// client has authenticated to the daemon: its address (daemonBookmarks), an
// optional name (daemonAliases) and, only when asked, its token in
// daemon-tokens.json. tui.json never receives the token.

// MaxDaemonTokenBytes bounds a daemon access token.
const MaxDaemonTokenBytes = 4096

var errDaemonToken = errors.New("daemon token must be 1 to 4096 visible ASCII characters, without spaces")

// validDaemonToken accepts visible ASCII only: tokens travel in an HTTP
// header. The error never contains the token.
func validDaemonToken(token string) error {
	if token == "" || len(token) > MaxDaemonTokenBytes {
		return errDaemonToken
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= ' ' || token[i] > '~' {
			return errDaemonToken
		}
	}
	return nil
}

// ValidateDaemonProfile checks the form fields without touching any file and
// returns the address in the form saved to daemonBookmarks. name may be
// empty; token is required. Errors never echo the input.
func ValidateDaemonProfile(rawURL, name, token string) (string, error) {
	u, err := normalizeDaemonURL(rawURL)
	if err != nil {
		return "", err
	}
	if _, err = normalizeDaemonAlias(name); err != nil {
		return "", err
	}
	if err = validDaemonToken(token); err != nil {
		return "", err
	}
	return u, nil
}

// AddVerifiedDaemon saves a daemon the caller has already authenticated to:
// the address (once), the name when given (an empty name keeps any existing
// one) and, when remember is set, the token for the address's endpoint.
// Without remember any token remembered for that endpoint is forgotten and
// no token file is created. Other daemons' names and tokens are unchanged.
// When tui.json cannot be written the previous tokens are restored.
func AddVerifiedDaemon(rawURL, name, token string, remember bool) error {
	return (Store{}).AddVerifiedDaemon(rawURL, name, token, remember)
}

func (s Store) AddVerifiedDaemon(rawURL, name, token string, remember bool) error {
	u, err := ValidateDaemonProfile(rawURL, name, token)
	if err != nil {
		return err
	}
	name, _ = normalizeDaemonAlias(name)
	key := DaemonAliasKey(u, false)
	return s.editPreferences(func() error {
		prefs := s.ReadPreferences()
		list, err := prefs.DaemonBookmarks()
		if err != nil {
			return err
		}
		aliases, err := prefs.DaemonAliases()
		if err != nil {
			return err
		}
		if !slices.Contains(list, u) {
			list = append(list, u)
		}
		updates := map[string]any{daemonBookmarksKey: list}
		if name != "" && aliases[key] != name {
			aliases[key] = name
			updates[daemonAliasesKey] = aliases
		}
		if !remember {
			token = ""
			if err := prefs.forgetFollow(key, updates); err != nil {
				return err
			}
		}
		return s.commitWithToken(key, token, updates)
	})
}
