package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/proto"
)

// Daemon aliases are client-local display names in tui.json
// ("daemonAliases"), keyed by DaemonAliasKey. They never hold credentials.

const (
	daemonAliasesKey = "daemonAliases"
	// LocalDaemonAliasKey names the daemon found by local discovery, whose
	// port may change between runs.
	LocalDaemonAliasKey = "local"
	// MaxDaemonAliasRunes bounds a daemon display name.
	MaxDaemonAliasRunes = 40
)

var errDaemonAlias = errors.New("daemon name must be at most 40 characters, without control or formatting characters")

// DaemonAliasKey returns the alias key of a connection: "local" for local
// discovery, otherwise the credential-free canonical WebSocket URL. An empty
// or root path means proto.WSPath, as in client.Dial. Invalid input yields "".
func DaemonAliasKey(address string, local bool) string {
	if local {
		return LocalDaemonAliasKey
	}
	u, err := normalizeDaemonURL(address)
	if err != nil {
		return ""
	}
	rest := u[strings.Index(u, "://")+3:]
	if i := strings.IndexByte(rest, '/'); i < 0 || rest[i:] == "/" {
		if i >= 0 {
			u = strings.TrimSuffix(u, "/")
		}
		u += proto.WSPath
	}
	return u
}

func canonicalAliasKey(key string) string {
	if key == LocalDaemonAliasKey {
		return key
	}
	return DaemonAliasKey(key, false)
}

func normalizeDaemonAlias(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxDaemonAliasRunes {
		return "", errDaemonAlias
	}
	for _, r := range name {
		// Cf covers bidi overrides/isolates and invisible marks.
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return "", errDaemonAlias
		}
	}
	return name, nil
}

func readDaemonAliases() (map[string]string, error) {
	path, err := prefsPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var prefs map[string]json.RawMessage
	if err = json.Unmarshal(data, &prefs); err != nil {
		return nil, fmt.Errorf("tui.json: %w", err)
	}
	var raw json.RawMessage
	for k, v := range prefs { // savePref matches keys case-insensitively
		if strings.EqualFold(k, daemonAliasesKey) {
			raw = v
		}
	}
	out := map[string]string{}
	if len(raw) == 0 || string(raw) == "null" {
		return out, nil
	}
	var saved map[string]string
	if json.Unmarshal(raw, &saved) != nil {
		return nil, errors.New("tui.json: daemonAliases must map daemon addresses to names")
	}
	for k, v := range saved {
		key := canonicalAliasKey(k)
		name, err := normalizeDaemonAlias(v)
		if key == "" || err != nil || name == "" {
			return nil, errors.New("tui.json: daemonAliases has an invalid entry")
		}
		out[key] = name
	}
	return out, nil
}

// DaemonAliases returns the saved names by alias key. A missing file or key
// is an empty map; a malformed value is an error and is never overwritten.
func DaemonAliases() (map[string]string, error) { return readDaemonAliases() }

// SetDaemonAlias names the daemon with alias key (or address) key; an empty
// name clears it. Other tui.json preferences are kept.
func SetDaemonAlias(key, name string) error {
	key = canonicalAliasKey(key)
	if key == "" {
		return errDaemonURL
	}
	name, err := normalizeDaemonAlias(name)
	if err != nil {
		return err
	}
	aliases, err := readDaemonAliases()
	if err != nil {
		return err
	}
	if name == "" {
		delete(aliases, key)
	} else {
		aliases[key] = name
	}
	return savePref(daemonAliasesKey, aliases)
}
