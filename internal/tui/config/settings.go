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
func readNamedPrefs(dst any) error {
	return prefError(readPrefs(dst))
}

func prefError(err error) error {
	switch err.(type) {
	case *json.SyntaxError, *json.UnmarshalTypeError:
		return fmt.Errorf("tui.json: %w", err)
	}
	return err
}

// Load reads presentation preferences on the client only. Theme and editor
// shortcuts can be changed in tui.json; no Pi settings are consulted.
func Load() (Theme, Bindings, error) {
	keys := DefaultBindings()
	var prefs struct {
		Theme       string
		Keybindings map[string]json.RawMessage
	}
	err := readPrefs(&prefs)
	if err != nil {
		return Theme{}, keys, err
	}
	for k, v := range prefs.Keybindings {
		keys.bindings[k], err = bindingValue(v)
		if err != nil {
			return Theme{}, keys, err
		}
	}
	theme, err := LoadTheme(cmp.Or(prefs.Theme, DefaultThemeName))
	return theme, keys, err
}

// Client preferences and tokens live in the state directory, never the agent dir.
func clientPath(name string) (string, error) {
	dir, err := endpoint.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// ThemeName returns the saved theme preference, or the default.
func ThemeName() string {
	var prefs struct{ Theme string }
	if readPrefs(&prefs) != nil || prefs.Theme == "" {
		return DefaultThemeName
	}
	return CanonicalThemeName(prefs.Theme)
}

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

const sidebarPositionError = "sidebarPosition must be \"left\" or \"right\", not %q"

// SaveSidebarPosition records "left" or "right" in tui.json, preserving
// every other preference.
func SaveSidebarPosition(position string) error {
	if position != "left" && position != "right" {
		return fmt.Errorf(sidebarPositionError, position)
	}
	return savePref("sidebarPosition", position)
}

// Click behaviour for files and links in messages (tui.json "linkClick").
const (
	LinkClickOpen    = "open" // links in the browser, local files in the editor
	LinkClickCopy    = "copy" // copy the link or path to the clipboard
	DefaultLinkClick = LinkClickOpen
)

const linkClickError = "linkClick must be \"open\" or \"copy\", not %q"

// SaveLinkClick records "open" or "copy" in tui.json, preserving every other
// preference.
func SaveLinkClick(mode string) error {
	if mode != LinkClickOpen && mode != LinkClickCopy {
		return fmt.Errorf(linkClickError, mode)
	}
	return savePref("linkClick", mode)
}

// choice reads one optional string. JSON null and absent keys use the default.
func choice(value *string, err error, fallback, message string, choices ...string) (string, error) {
	if err != nil || value == nil {
		return fallback, err
	}
	if v := strings.ToLower(strings.TrimSpace(*value)); slices.Contains(choices, v) {
		return v, nil
	}
	return fallback, fmt.Errorf("tui.json: "+message, *value)
}

func LinkClick() (string, error) {
	var prefs struct{ LinkClick *string }
	err := readNamedPrefs(&prefs)
	return choice(prefs.LinkClick, err, DefaultLinkClick, linkClickError, LinkClickOpen, LinkClickCopy)
}

const (
	MessageStyle1       = "style1" // bordered messages; tool results use a single gutter
	MessageStyle2       = "style2" // minimal: no borders, soft theme-derived backgrounds
	MessageStyle3       = "style3" // left ownership markers; only user bubbles use the selected-session background
	DefaultMessageStyle = MessageStyle2
)

// MessageStyles lists the accepted message list styles in display order.
func MessageStyles() []string { return []string{MessageStyle1, MessageStyle2, MessageStyle3} }

const messageStyleError = "messageStyle must be \"style1\", \"style2\" or \"style3\", not %q"

// SaveMessageStyle records the message list style in tui.json, preserving
// every other preference.
func SaveMessageStyle(style string) error {
	if !slices.Contains(MessageStyles(), style) {
		return fmt.Errorf(messageStyleError, style)
	}
	return savePref("messageStyle", style)
}

func MessageStyle() (string, error) {
	var prefs struct{ MessageStyle *string }
	err := readNamedPrefs(&prefs)
	return choice(prefs.MessageStyle, err, DefaultMessageStyle, messageStyleError, MessageStyles()...)
}

// RouteThinking returns only explicit choices, never automatic fallbacks.
func RouteThinking() (map[string]string, error) {
	var prefs struct {
		RouteThinking map[string]string `json:"routeThinking"`
	}
	if err := readPrefs(&prefs); err != nil {
		return nil, err
	}
	if prefs.RouteThinking == nil {
		prefs.RouteThinking = map[string]string{}
	}
	return prefs.RouteThinking, nil
}

func SaveRouteThinking(key, level string) error {
	levels, err := RouteThinking()
	if err != nil {
		return err
	}
	levels[key] = level
	return savePref("routeThinking", levels)
}

// RouteSpeed returns explicit native speed choices; "auto" is never stored.
func RouteSpeed() (map[string]string, error) {
	var prefs struct {
		RouteSpeed map[string]string `json:"routeSpeed"`
	}
	if err := readPrefs(&prefs); err != nil {
		return nil, err
	}
	if prefs.RouteSpeed == nil {
		prefs.RouteSpeed = map[string]string{}
	}
	return prefs.RouteSpeed, nil
}

// SaveRouteSpeed records level for key; an empty level removes the choice.
func SaveRouteSpeed(key, level string) error {
	levels, err := RouteSpeed()
	if err != nil {
		return err
	}
	if level == "" {
		delete(levels, key)
	} else {
		levels[key] = level
	}
	return savePref("routeSpeed", levels)
}

// savePref replaces one top-level key of tui.json (case-insensitively, the
// way encoding/json reads it) and writes the file atomically.
func savePref(key string, value any) error {
	return savePrefs(map[string]any{key: value})
}

// savePrefs replaces several top-level keys in one atomic file replacement.
func savePrefs(values map[string]any) error {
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
		if prefs[key], err = json.Marshal(value); err != nil {
			return err
		}
	}
	out, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return statefile.WriteOptions{Pattern: "tui.json.*", ExactMode: true}.Write(path, append(out, '\n'))
}

// DefaultSidebarPosition: Mogu puts the sidebar on the left unless
// tui.json says "sidebarPosition": "right".
const DefaultSidebarPosition = "left"

func SidebarPosition() (string, error) {
	var prefs struct{ SidebarPosition *string }
	err := readNamedPrefs(&prefs)
	return choice(prefs.SidebarPosition, err, DefaultSidebarPosition, sidebarPositionError, "left", "right")
}
