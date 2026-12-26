package config

import (
	"errors"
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
		return strings.TrimSuffix(u, "/") + proto.WSPath
	}
	return u
}

func canonicalAliasKey(key string) string {
	return DaemonAliasKey(key, key == LocalDaemonAliasKey)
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

// DaemonAliases returns canonical names. Malformed values are never overwritten.
func DaemonAliases() (map[string]string, error) {
	return (Store{}).DaemonAliases()
}
func (s Store) DaemonAliases() (map[string]string, error) {
	return s.ReadPreferences().DaemonAliases()
}
func (a Preferences) DaemonAliases() (map[string]string, error) {
	if a.err != nil {
		return nil, prefError(a.err)
	}
	if a.raw.DaemonAliases.err != nil {
		return nil, errors.New("tui.json: daemonAliases must map daemon addresses to names")
	}
	saved := a.raw.DaemonAliases.value
	out := make(map[string]string, len(saved))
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

// SetDaemonAlias names the daemon with alias key (or address) key; an empty
// name clears it. Other tui.json preferences are kept.
func SetDaemonAlias(key, name string) error {
	return (Store{}).SetDaemonAlias(key, name)
}

func (s Store) SetDaemonAlias(key, name string) error {
	key = canonicalAliasKey(key)
	if key == "" {
		return errDaemonURL
	}
	name, err := normalizeDaemonAlias(name)
	if err != nil {
		return err
	}
	return s.editPreferences(func() error {
		aliases, err := s.DaemonAliases()
		if err != nil {
			return err
		}
		if name == "" {
			delete(aliases, key)
		} else {
			aliases[key] = name
		}
		return s.commit(map[string]any{daemonAliasesKey: aliases})
	})
}
