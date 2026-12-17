package config

import (
	"errors"
	"fmt"
	"slices"

	"github.com/yaocccc/mogu/internal/endpoint"
)

// Daemon bookmarks are WebSocket addresses this client remembers in tui.json
// ("daemonBookmarks"). They hold only the address: never a token, user info,
// query or fragment, so no credential is ever written to the file.

const daemonBookmarksKey = "daemonBookmarks"

var errDaemonURL = errors.New("daemon address must be ws:// or wss:// with a host and optional port and path, without credentials, query or fragment")

// normalizeDaemonURL validates raw and returns its canonical form: the scheme
// and host lowercased, the path kept as given (including a trailing slash).
// Errors never echo the input, which may contain a secret.
func normalizeDaemonURL(raw string) (string, error) {
	s, ok := endpoint.Bookmark(raw)
	if !ok {
		return "", errDaemonURL
	}
	return s, nil
}

// DaemonBookmarks returns the saved list. A missing file or key is an
// empty list; a malformed file, key or entry is an error, so callers never
// overwrite it.
func DaemonBookmarks() ([]string, error) {
	return ReadPreferences().DaemonBookmarks()
}
func (a Preferences) DaemonBookmarks() ([]string, error) {
	if a.err != nil {
		return nil, prefError(a.err)
	}
	list, err := optional[[]string](a.raw.DaemonBookmarks)
	if err != nil {
		return nil, errors.New("tui.json: daemonBookmarks must be a list of ws:// or wss:// addresses")
	}
	for i, raw := range list {
		u, err := normalizeDaemonURL(raw)
		if err != nil {
			return nil, fmt.Errorf("tui.json: daemonBookmarks[%d]: %w", i, err)
		}
		list[i] = u
	}
	return list, nil
}

// AddDaemonBookmark saves raw after normalizing it. An address already saved
// (compared in canonical form) is not added twice. A malformed tui.json or
// list is reported and left untouched.
func AddDaemonBookmark(raw string) error {
	u, err := normalizeDaemonURL(raw)
	if err != nil {
		return err
	}
	return editPreferences(func() error {
		list, err := DaemonBookmarks()
		if err != nil {
			return err
		}
		if slices.Contains(list, u) {
			return nil
		}
		return commitPrefs(map[string]any{daemonBookmarksKey: append(list, u)})
	})
}

// RemoveDaemonBookmark removes the saved address raw and, when no remaining
// saved address shares its endpoint, that endpoint's name and remembered
// token and startup preference. The preferences change in one write. The token is removed
// first and restored if tui.json cannot be written, so it never outlives
// its last address. A missing address leaves the file untouched; the
// local daemon's name and other daemons are never removed.
func RemoveDaemonBookmark(raw string) error {
	u, err := normalizeDaemonURL(raw)
	if err != nil {
		return err
	}
	return editPreferences(func() error {
		prefs := ReadPreferences()
		list, err := prefs.DaemonBookmarks()
		if err != nil {
			return err
		}
		kept := slices.DeleteFunc(list, func(saved string) bool { return saved == u })
		if len(kept) == len(list) {
			return nil
		}
		aliases, err := prefs.DaemonAliases()
		if err != nil {
			return err
		}
		updates := map[string]any{daemonBookmarksKey: kept}
		key := DaemonAliasKey(u, false)
		shared := slices.ContainsFunc(kept, func(saved string) bool { return DaemonAliasKey(saved, false) == key })
		if _, named := aliases[key]; named && !shared && key != LocalDaemonAliasKey {
			delete(aliases, key)
			updates[daemonAliasesKey] = aliases
		}
		if shared {
			return commitPrefs(updates)
		}
		if err := prefs.forgetFollow(key, updates); err != nil {
			return err
		}
		return commitWithToken(key, "", updates)
	})
}
