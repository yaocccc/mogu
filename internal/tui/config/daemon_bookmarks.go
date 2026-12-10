package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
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
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "?#@") {
		return "", errDaemonURL
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", errDaemonURL
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errDaemonURL
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ws" && scheme != "wss" {
		return "", errDaemonURL
	}
	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return "", errDaemonURL
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", errDaemonURL
		}
	}
	for _, r := range u.Path { // decoded: rejects %00-style controls
		if unicode.IsControl(r) {
			return "", errDaemonURL
		}
	}
	return scheme + "://" + strings.ToLower(u.Host) + u.EscapedPath(), nil
}

// readDaemonBookmarks returns the saved list. A missing file or key is an
// empty list; a malformed file, key or entry is an error, so callers never
// overwrite it.
func readDaemonBookmarks() ([]string, error) {
	path, err := prefsPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var prefs struct {
		DaemonBookmarks json.RawMessage
	}
	if err = json.Unmarshal(data, &prefs); err != nil {
		return nil, fmt.Errorf("tui.json: %w", err)
	}
	if len(prefs.DaemonBookmarks) == 0 || string(prefs.DaemonBookmarks) == "null" {
		return nil, nil
	}
	var list []string
	if json.Unmarshal(prefs.DaemonBookmarks, &list) != nil {
		return nil, errors.New("tui.json: daemonBookmarks must be a list of ws:// or wss:// addresses")
	}
	out := make([]string, 0, len(list))
	for i, raw := range list {
		u, err := normalizeDaemonURL(raw)
		if err != nil {
			return nil, fmt.Errorf("tui.json: daemonBookmarks[%d]: %w", i, err)
		}
		out = append(out, u)
	}
	return out, nil
}

// DaemonBookmarks returns the saved daemon addresses in canonical form.
func DaemonBookmarks() ([]string, error) { return readDaemonBookmarks() }

// AddDaemonBookmark saves raw after normalizing it. An address already saved
// (compared in canonical form) is not added twice. A malformed tui.json or
// list is reported and left untouched.
func AddDaemonBookmark(raw string) error {
	u, err := normalizeDaemonURL(raw)
	if err != nil {
		return err
	}
	list, err := readDaemonBookmarks()
	if err != nil {
		return err
	}
	for _, saved := range list {
		if saved == u {
			return nil
		}
	}
	return savePref(daemonBookmarksKey, append(list, u))
}

// RemoveDaemonBookmark removes the saved address raw and, when no remaining
// saved address shares its endpoint, that endpoint's name and remembered
// token. Both tui.json keys are replaced in one write; the token is removed
// first and restored if tui.json cannot be written, so it never outlives
// its last address. A missing address leaves the file untouched; the
// local daemon's name and other daemons are never removed.
func RemoveDaemonBookmark(raw string) error {
	u, err := normalizeDaemonURL(raw)
	if err != nil {
		return err
	}
	list, err := readDaemonBookmarks()
	if err != nil {
		return err
	}
	kept := make([]string, 0, len(list))
	found := false
	for _, saved := range list {
		if saved == u {
			found = true
		} else {
			kept = append(kept, saved)
		}
	}
	if !found {
		return nil
	}
	aliases, err := readDaemonAliases()
	if err != nil {
		return err
	}
	updates := map[string]any{daemonBookmarksKey: kept}
	key := DaemonAliasKey(u, false)
	shared := false
	for _, saved := range kept {
		shared = shared || DaemonAliasKey(saved, false) == key
	}
	if _, named := aliases[key]; named && !shared && key != LocalDaemonAliasKey {
		delete(aliases, key)
		updates[daemonAliasesKey] = aliases
	}
	if shared {
		return savePrefs(updates)
	}
	before, err := readDaemonTokens()
	if err != nil {
		return err
	}
	after := make(map[string]string, len(before))
	for k, v := range before {
		if k != key {
			after[k] = v
		}
	}
	return commitWithTokens(before, after, updates)
}
