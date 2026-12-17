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

// Decode only the fields a caller needs. A malformed optional preference
// must not prevent loading unrelated settings.
func readPrefs(dst any) error {
	path, err := clientPath("tui.json")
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
		Theme                                                       preferenceValue[string]
		Keybindings                                                 preferenceValue[map[string]json.RawMessage]
		SidebarPosition, LinkClick, MessageStyle                    preferenceValue[*string]
		TerminalMode                                                preferenceValue[*string]
		TerminalWidth, TerminalHeight                               preferenceValue[*int]
		HiddenPluginMeters, HiddenPluginSidebar                     preferenceValue[[]string]
		DaemonFollowAtStartup                                       preferenceValue[[]string]
		Dashboard, DashboardWelcome, DaemonBookmarks, DaemonAliases json.RawMessage
	}
	err error
}

func ReadPreferences() (a Preferences) {
	a.err = readPrefs(&a.raw)
	return a
}

func optional[T any](data json.RawMessage) (v T, err error) {
	if len(data) != 0 {
		err = json.Unmarshal(data, &v)
	}
	return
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

func Load() (Theme, Bindings, error) { return ReadPreferences().Load() }

// Client preferences and tokens live in the state directory, never the agent dir.
func clientPath(name string) (string, error) {
	dir, err := endpoint.StateDir()
	if err != nil {
		return "", err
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

func ThemeName() string { return ReadPreferences().ThemeName() }

// SaveTheme records the theme in tui.json, preserving every other preference.
func SaveTheme(name string) error {
	if _, err := LoadTheme(name); err != nil {
		return err
	}
	return savePref("theme", name)
}

// LoadLanguage returns the "language" preference in tui.json ("en" or "zh").
// When it is missing or invalid, or the file cannot be read, the client's
// locale decides (LC_ALL, LC_MESSAGES, LANG); English is the fallback.
func LoadLanguage() i18n.Language { return loadLanguage(os.Getenv) }

func loadLanguage(getenv func(string) string) i18n.Language {
	var prefs struct{ Language string }
	if readPrefs(&prefs) == nil {
		if l := i18n.Language(strings.ToLower(strings.TrimSpace(prefs.Language))); l.Valid() {
			return l
		}
	}
	return i18n.Detect(getenv)
}

// SaveLanguage records the UI language in tui.json, preserving every other
// preference.
func SaveLanguage(l i18n.Language) error {
	if !l.Valid() {
		return fmt.Errorf("language must be \"en\" or \"zh\", not %q", l)
	}
	return savePref("language", string(l))
}

const (
	DefaultSidebarPosition = "left"
	LinkClickOpen          = "open" // links in the browser, local files in the editor
	LinkClickCopy          = "copy" // copy the link or path to the clipboard
	DefaultLinkClick       = LinkClickOpen
	MessageStyle1          = "style1" // bordered messages; tool results use a single gutter
	MessageStyle2          = "style2" // minimal: no borders, soft theme-derived backgrounds
	MessageStyle3          = "style3" // left ownership markers; only user bubbles use the selected-session background
	DefaultMessageStyle    = MessageStyle2
	TerminalFloating       = "floating" // a framed window over the interface
	TerminalPane           = "pane"     // replaces the message area and editor
)

type choice struct {
	key, fallback, message string
	values                 []string
}

var (
	sidebar  = choice{"sidebarPosition", DefaultSidebarPosition, `sidebarPosition must be "left" or "right", not %q`, []string{"left", "right"}}
	link     = choice{"linkClick", DefaultLinkClick, `linkClick must be "open" or "copy", not %q`, []string{LinkClickOpen, LinkClickCopy}}
	termMode = choice{"terminalMode", TerminalFloating, `terminalMode must be "floating" or "pane", not %q`, []string{TerminalFloating, TerminalPane}}
	style    = choice{"messageStyle", DefaultMessageStyle, `messageStyle must be "style1", "style2" or "style3", not %q`, []string{MessageStyle1, MessageStyle2, MessageStyle3}}
)

func (c choice) save(value string) error {
	if !slices.Contains(c.values, value) {
		return fmt.Errorf(c.message, value)
	}
	return savePref(c.key, value)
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

func (a Preferences) SidebarPosition() (string, error) {
	return a.choice(sidebar, a.raw.SidebarPosition)
}
func (a Preferences) LinkClick() (string, error)    { return a.choice(link, a.raw.LinkClick) }
func (a Preferences) MessageStyle() (string, error) { return a.choice(style, a.raw.MessageStyle) }

func SidebarPosition() (string, error)       { return ReadPreferences().SidebarPosition() }
func LinkClick() (string, error)             { return ReadPreferences().LinkClick() }
func MessageStyle() (string, error)          { return ReadPreferences().MessageStyle() }
func MessageStyles() []string                { return slices.Clone(style.values) }
func SaveSidebarPosition(value string) error { return sidebar.save(value) }
func SaveLinkClick(value string) error       { return link.save(value) }
func SaveMessageStyle(value string) error    { return style.save(value) }

// TerminalMode is how the terminal is shown: floating or replacing the message area.
func (a Preferences) TerminalMode() (string, error) { return a.choice(termMode, a.raw.TerminalMode) }
func SaveTerminalMode(value string) error           { return termMode.save(value) }

// Floating terminal size, as whole percentages of the screen per dimension.
const (
	DefaultTerminalPercent = 85
	MinTerminalPercent     = 40
	MaxTerminalPercent     = 100
)

func terminalPercent(key string, data preferenceValue[*int], fileErr error) (int, error) {
	if err := cmp.Or(fileErr, data.err); err != nil || data.value == nil {
		return DefaultTerminalPercent, prefError(err)
	}
	if v := *data.value; v < MinTerminalPercent || v > MaxTerminalPercent {
		return DefaultTerminalPercent, fmt.Errorf("tui.json: %s must be %d-%d, not %d", key, MinTerminalPercent, MaxTerminalPercent, v)
	}
	return *data.value, nil
}

// TerminalSize returns the floating terminal's width and height percentages.
// Absent or null use the default; an invalid dimension falls back on its own.
func (a Preferences) TerminalSize() (width, height int, err error) {
	width, werr := terminalPercent("terminalWidth", a.raw.TerminalWidth, a.err)
	height, herr := terminalPercent("terminalHeight", a.raw.TerminalHeight, a.err)
	return width, height, cmp.Or(werr, herr)
}

// SaveTerminalSize records both percentages in one atomic write.
func SaveTerminalSize(width, height int) error {
	for _, v := range []int{width, height} {
		if v < MinTerminalPercent || v > MaxTerminalPercent {
			return fmt.Errorf("terminal size must be %d-%d%%, not %d", MinTerminalPercent, MaxTerminalPercent, v)
		}
	}
	return savePrefs(map[string]any{"terminalWidth": width, "terminalHeight": height})
}

// Route preferences are independent maps. Decode only the requested map
// so a malformed speed preference cannot erase a thinking choice, or vice versa.
type RoutePreference string

const (
	RouteThinking RoutePreference = "routeThinking"
	RouteSpeed    RoutePreference = "routeSpeed"
)

func (pref RoutePreference) read() (map[string]string, error) {
	var levels map[string]string
	var err error
	if pref == RouteSpeed {
		var raw struct{ RouteSpeed map[string]string }
		err = readPrefs(&raw)
		levels = raw.RouteSpeed
	} else {
		var raw struct{ RouteThinking map[string]string }
		err = readPrefs(&raw)
		levels = raw.RouteThinking
	}
	if err != nil || levels == nil {
		levels = map[string]string{}
	}
	return levels, err
}

// Values returns a mutable local copy even when the file cannot be loaded.
// Save re-reads the file before writing and never overwrites malformed data.
func (pref RoutePreference) Values(local *map[string]string) map[string]string {
	if *local == nil {
		*local, _ = pref.read()
	}
	return *local
}

func (pref RoutePreference) Save(local *map[string]string, key, level string) error {
	set := func(levels map[string]string) {
		if pref == RouteSpeed && level == "" {
			delete(levels, key)
		} else {
			levels[key] = level
		}
	}
	// The choice applies to this session even when it cannot be saved.
	set(pref.Values(local))
	return editPreferences(func() error {
		levels, err := pref.read()
		if err != nil {
			return err
		}
		set(levels)
		return commitPrefs(map[string]any{string(pref): levels})
	})
}

// ModelGroup is the model panel's last active backend group: nil when
// unset, "" for All, otherwise a backend ID.
func ModelGroup() (*string, error) {
	var raw struct{ ModelGroup *string }
	err := readPrefs(&raw)
	return raw.ModelGroup, prefError(err)
}
func SaveModelGroup(id string) error { return savePref("modelGroup", id) }

// savePref replaces one top-level key of tui.json (case-insensitively, the
// way encoding/json reads it) and writes the file atomically.
func savePref(key string, value any) error {
	return savePrefs(map[string]any{key: value})
}

func savePrefs(values map[string]any) error {
	return editPreferences(func() error { return commitPrefs(values) })
}

// All tui.json and daemon-tokens.json writers share this sidecar. Acquire
// it before reading a list or map that will be changed and written back.
func editPreferences(edit func() error) (err error) {
	path, err := clientPath("tui.json.lock")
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

// Tests replace commitPrefs to simulate a failed preference write.
var commitPrefs = writePrefsLocked

// An untyped nil removes an obsolete key. A typed nil still encodes as null.
func writePrefsLocked(values map[string]any) error {
	path, err := clientPath("tui.json")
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
