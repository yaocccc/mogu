package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/statefile"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// Store reads and writes client preferences, active tabs and remembered daemon
// tokens under Dir. An empty Dir uses endpoint.StateDir (MOGU_STATE_DIR).
type Store struct {
	Dir string
}

// Decode only the fields a caller needs. A malformed optional preference
// must not prevent loading unrelated settings.
func readPrefs(dst any) error { return (Store{}).readPrefs(dst) }

func (s Store) readPrefs(dst any) error {
	path, err := s.clientPath("tui.json")
	if err != nil {
		return err
	}
	return decodePrefs(path, dst)
}

func decodePrefs(path string, dst any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

// Preserve filesystem errors and identify decoding errors in user notices.
func prefError(err error) error {
	switch err.(type) {
	case *json.SyntaxError, *json.UnmarshalTypeError:
		return fmt.Errorf("tui.json: %w", err)
	}
	return err
}

// Decode each setting independently. Reusing its destination preserves
// encoding/json's merging of repeated, case-insensitive map fields. Keep
// the first error so a later spelling cannot hide malformed data.
type preferenceValue[T any] struct {
	value T
	err   error
}

func (p *preferenceValue[T]) UnmarshalJSON(raw []byte) error {
	if p.err == nil {
		p.err = json.Unmarshal(raw, &p.value)
	}
	return nil
}

// Preferences holds one read of tui.json. A malformed optional setting
// cannot prevent loading unrelated preferences.
type Preferences struct {
	raw struct {
		Theme                   preferenceValue[string]
		Language                preferenceValue[string]
		Keybindings             preferenceValue[map[string]json.RawMessage]
		LinkClick, MessageStyle preferenceValue[*string]
		HiddenPluginSidebar     preferenceValue[[]string]
		DaemonFollowAtStartup   preferenceValue[[]string]
		Dashboard               preferenceValue[DashboardLayout]
		DashboardWelcome        preferenceValue[*string]
		DaemonBookmarks         preferenceValue[[]string]
		DaemonAliases           preferenceValue[map[string]string]
	}
	err error
}

func ReadPreferences() Preferences { return (Store{}).ReadPreferences() }

func (s Store) ReadPreferences() (a Preferences) {
	a.err = s.readPrefs(&a.raw)
	return a
}

func (a Preferences) Load() (Theme, Bindings, error) {
	keys := DefaultBindings()
	if err := cmp.Or(a.err, a.raw.Theme.err, a.raw.Keybindings.err); err != nil {
		return Theme{}, keys, err
	}
	for k, v := range a.raw.Keybindings.value {
		binding, err := bindingValue(v)
		keys.bindings[k] = binding
		if err != nil {
			return Theme{}, keys, err
		}
	}
	theme, err := LoadTheme(cmp.Or(a.raw.Theme.value, DefaultThemeName))
	return theme, keys, err
}

// Client preferences and tokens live in the state directory, never the agent dir.
func (s Store) clientPath(name string) (string, error) {
	dir := s.Dir
	if dir == "" {
		var err error
		dir, err = endpoint.StateDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, name), nil
}

// ThemeName returns the saved theme preference, or the default.
func (a Preferences) ThemeName() string {
	if a.err != nil || a.raw.Theme.err != nil {
		return DefaultThemeName
	}
	return CanonicalThemeName(cmp.Or(a.raw.Theme.value, DefaultThemeName))
}

// SaveTheme records the theme in tui.json, preserving every other preference.
func SaveTheme(name string) error { return (Store{}).SaveTheme(name) }

func (s Store) SaveTheme(name string) error {
	if _, err := LoadTheme(name); err != nil {
		return err
	}
	return s.savePref("theme", name)
}

// LoadLanguage returns the "language" preference in tui.json ("en" or "zh").
// When it is missing or invalid, or the file cannot be read, the client's
// locale decides (LC_ALL, LC_MESSAGES, LANG); English is the fallback.
func LoadLanguage() i18n.Language           { return (Store{}).LoadLanguage() }
func (s Store) LoadLanguage() i18n.Language { return s.ReadPreferences().Language() }

// Language returns the "language" preference from an existing tui.json read,
// falling back to the process locale.
func (a Preferences) Language() i18n.Language { return a.language(os.Getenv) }

func (a Preferences) language(getenv func(string) string) i18n.Language {
	if a.err == nil && a.raw.Language.err == nil {
		if l := i18n.Language(strings.ToLower(strings.TrimSpace(a.raw.Language.value))); l.Valid() {
			return l
		}
	}
	return i18n.Detect(getenv)
}

// SaveLanguage records the UI language in tui.json, preserving every other
// preference.
func SaveLanguage(l i18n.Language) error { return (Store{}).SaveLanguage(l) }

func (s Store) SaveLanguage(l i18n.Language) error {
	if !l.Valid() {
		return fmt.Errorf("language must be \"en\" or \"zh\", not %q", l)
	}
	return s.savePref("language", string(l))
}

const (
	LinkClickOpen       = "open" // links in the browser, local files in the editor
	LinkClickCopy       = "copy" // copy the link or path to the clipboard
	DefaultLinkClick    = LinkClickOpen
	MessageStyle1       = "style1" // bordered messages; tool results use a single gutter
	MessageStyle2       = "style2" // minimal: no borders, soft theme-derived backgrounds
	MessageStyle3       = "style3" // left ownership markers; only user bubbles use the selected-session background
	DefaultMessageStyle = MessageStyle2
)

type choice struct {
	key, fallback, message string
	values                 []string
}

var (
	link  = choice{"linkClick", DefaultLinkClick, `linkClick must be "open" or "copy", not %q`, []string{LinkClickOpen, LinkClickCopy}}
	style = choice{"messageStyle", DefaultMessageStyle, `messageStyle must be "style1", "style2" or "style3", not %q`, []string{MessageStyle1, MessageStyle2, MessageStyle3}}
)

func (s Store) saveChoice(c choice, value string) error {
	if !slices.Contains(c.values, value) {
		return fmt.Errorf(c.message, value)
	}
	return s.savePref(c.key, value)
}

// Absent and null use the default. Reads also accept mixed case and padding.
func (a Preferences) choice(c choice, data preferenceValue[*string]) (string, error) {
	value := data.value
	if err := cmp.Or(a.err, data.err); err != nil || value == nil {
		return c.fallback, prefError(err)
	}
	v := strings.TrimSpace(*value)
	for _, choice := range c.values {
		if strings.EqualFold(v, choice) {
			return choice, nil
		}
	}
	return c.fallback, fmt.Errorf("tui.json: "+c.message, *value)
}

func (a Preferences) LinkClick() (string, error)    { return a.choice(link, a.raw.LinkClick) }
func (a Preferences) MessageStyle() (string, error) { return a.choice(style, a.raw.MessageStyle) }

func MessageStyles() []string                       { return slices.Clone(style.values) }
func SaveLinkClick(value string) error              { return (Store{}).SaveLinkClick(value) }
func SaveMessageStyle(value string) error           { return (Store{}).SaveMessageStyle(value) }
func (s Store) SaveLinkClick(value string) error    { return s.saveChoice(link, value) }
func (s Store) SaveMessageStyle(value string) error { return s.saveChoice(style, value) }

// Route preferences are independent maps. A malformed map must not
// prevent reading or saving another preference.
type RoutePreference string

const (
	LastRoute     RoutePreference = "lastRoute"
	RouteThinking RoutePreference = "routeThinking"
	RouteSpeed    RoutePreference = "routeSpeed"
)

func (pref RoutePreference) read() (map[string]string, error) {
	return (Store{}).readRoute(pref)
}

func (s Store) readRoute(pref RoutePreference) (map[string]string, error) {
	var raw struct {
		LastRoute, RouteThinking, RouteSpeed preferenceValue[map[string]string]
	}
	err := s.readPrefs(&raw)
	field := raw.RouteThinking
	switch pref {
	case LastRoute:
		field = raw.LastRoute
	case RouteSpeed:
		field = raw.RouteSpeed
	}
	if err = cmp.Or(err, field.err); err != nil || field.value == nil {
		return map[string]string{}, err
	}
	return field.value, nil
}

// Values returns a mutable local copy even when the file cannot be loaded.
// Save re-reads the file before writing and never overwrites malformed data.
func (pref RoutePreference) Values(local *map[string]string) map[string]string {
	return (Store{}).RouteValues(pref, local)
}

func (s Store) RouteValues(pref RoutePreference, local *map[string]string) map[string]string {
	if *local == nil {
		*local, _ = s.readRoute(pref)
	}
	return *local
}

func (pref RoutePreference) Save(local *map[string]string, key, level string) error {
	return (Store{}).SaveRoute(pref, local, key, level)
}

func (s Store) SaveRoute(pref RoutePreference, local *map[string]string, key, level string) error {
	set := func(levels map[string]string) {
		if pref == RouteSpeed && level == "" {
			delete(levels, key)
		} else {
			levels[key] = level
		}
	}
	// The choice applies to this session even when it cannot be saved.
	set(s.RouteValues(pref, local))
	return s.editPreferences(func() error {
		levels, err := s.readRoute(pref)
		if err != nil {
			return err
		}
		set(levels)
		return s.commit(map[string]any{string(pref): levels})
	})
}

// savePref replaces one top-level key of tui.json (case-insensitively, the
// way encoding/json reads it) and writes the file atomically.
func savePref(key string, value any) error {
	return (Store{}).savePref(key, value)
}

func (s Store) savePref(key string, value any) error {
	return s.savePrefs(map[string]any{key: value})
}

func (s Store) savePrefs(values map[string]any) error {
	return s.editPreferences(func() error { return s.commit(values) })
}

// All tui.json and daemon-tokens.json writers share this sidecar. Acquire
// it before reading a list or map that will be changed and written back.
func (s Store) editPreferences(edit func() error) (err error) {
	path, err := s.clientPath("tui.json.lock")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	release, err := statefile.LockPreferences(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	return edit()
}

// Tests replace commitPrefs to simulate a failed preference write on the default store.
var commitPrefs = (Store{}).writePrefsLocked

func (s Store) commit(values map[string]any) error {
	if s.Dir == "" {
		return commitPrefs(values)
	}
	return s.writePrefsLocked(values)
}

// An untyped nil removes an obsolete key. A typed nil still encodes as null.
func (s Store) writePrefsLocked(values map[string]any) error {
	path, err := s.clientPath("tui.json")
	if err != nil {
		return err
	}
	prefs := map[string]json.RawMessage{}
	if err := decodePrefs(path, &prefs); err != nil {
		return prefError(err)
	}
	if prefs == nil { // JSON null is not a preferences object
		return errors.New("tui.json: expected an object")
	}
	for key, value := range values {
		for k := range prefs {
			if strings.EqualFold(k, key) {
				delete(prefs, k)
			}
		}
		if value == nil {
			continue
		}
		if prefs[key], err = json.Marshal(value); err != nil {
			return err
		}
	}
	out, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteOptions{Pattern: "tui.json.*", ExactMode: true}.Write(path, append(out, '\n'))
}
