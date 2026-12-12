package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"os"
	"path/filepath"
	"strings"
)

// Load reads presentation preferences on the client only. Theme and editor
// shortcuts can be changed in tui.json; no Pi settings are consulted.
func Load() (Theme, Bindings, error) {
	keys := DefaultBindings()
	var prefs struct {
		Theme       string
		Keybindings map[string]json.RawMessage
	}
	dir, err := endpoint.StateDir()
	if err != nil {
		return Theme{}, keys, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "tui.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Theme{}, keys, err
	}
	if err == nil {
		if err = json.Unmarshal(data, &prefs); err != nil {
			return Theme{}, keys, err
		}
	}
	for k, v := range prefs.Keybindings {
		keys.bindings[k], err = bindingValue(v)
		if err != nil {
			return Theme{}, keys, err
		}
	}
	if prefs.Theme == "" {
		prefs.Theme = DefaultThemeName
	}
	theme, err := LoadTheme(prefs.Theme)
	return theme, keys, err
}

// prefsPath returns the client-local preference file (never the agent dir).
func prefsPath() (string, error) {
	dir, err := endpoint.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tui.json"), nil
}

// ThemeName returns the saved theme preference, or the default.
func ThemeName() string {
	path, err := prefsPath()
	if err != nil {
		return DefaultThemeName
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DefaultThemeName
	}
	var prefs struct{ Theme string }
	if json.Unmarshal(data, &prefs) != nil || prefs.Theme == "" {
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
	if path, err := prefsPath(); err == nil {
		if data, err := os.ReadFile(path); err == nil {
			var prefs struct{ Language string }
			if json.Unmarshal(data, &prefs) == nil {
				if l := i18n.Language(strings.ToLower(strings.TrimSpace(prefs.Language))); l.Valid() {
					return l
				}
			}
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

// SaveSidebarPosition records "left" or "right" in tui.json, preserving
// every other preference.
func SaveSidebarPosition(position string) error {
	if position != "left" && position != "right" {
		return fmt.Errorf("sidebarPosition must be \"left\" or \"right\", not %q", position)
	}
	return savePref("sidebarPosition", position)
}

// Click behaviour for files and links in messages (tui.json "linkClick").
const (
	LinkClickOpen    = "open" // links in the browser, local files in the editor
	LinkClickCopy    = "copy" // copy the link or path to the clipboard
	DefaultLinkClick = LinkClickOpen
)

// SaveLinkClick records "open" or "copy" in tui.json, preserving every other
// preference.
func SaveLinkClick(mode string) error {
	if mode != LinkClickOpen && mode != LinkClickCopy {
		return fmt.Errorf("linkClick must be \"open\" or \"copy\", not %q", mode)
	}
	return savePref("linkClick", mode)
}

// LinkClick returns "open" or "copy" from tui.json. A missing file or key
// means the default; any other value is an error naming the accepted values
// (the caller falls back to the default and tells the user).
func LinkClick() (string, error) {
	path, err := prefsPath()
	if err != nil {
		return DefaultLinkClick, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultLinkClick, nil
	}
	if err != nil {
		return DefaultLinkClick, err
	}
	var prefs struct {
		LinkClick *string
	}
	if err = json.Unmarshal(data, &prefs); err != nil {
		return DefaultLinkClick, fmt.Errorf("tui.json: %w", err)
	}
	if prefs.LinkClick == nil {
		return DefaultLinkClick, nil
	}
	switch v := strings.ToLower(strings.TrimSpace(*prefs.LinkClick)); v {
	case LinkClickOpen, LinkClickCopy:
		return v, nil
	}
	return DefaultLinkClick, fmt.Errorf("tui.json: linkClick must be \"open\" or \"copy\", not %q", *prefs.LinkClick)
}

const (
	MessageStyle1       = "style1" // bordered messages; tool results use a single gutter
	MessageStyle2       = "style2" // minimal: no borders, soft theme-derived backgrounds
	MessageStyle3       = "style3" // left ownership markers; only user bubbles use the selected-session background
	DefaultMessageStyle = MessageStyle2
)

// MessageStyles lists the accepted message list styles in display order.
func MessageStyles() []string { return []string{MessageStyle1, MessageStyle2, MessageStyle3} }

func validMessageStyle(s string) bool {
	return s == MessageStyle1 || s == MessageStyle2 || s == MessageStyle3
}

// SaveMessageStyle records the message list style in tui.json, preserving
// every other preference.
func SaveMessageStyle(style string) error {
	if !validMessageStyle(style) {
		return fmt.Errorf("messageStyle must be \"style1\", \"style2\" or \"style3\", not %q", style)
	}
	return savePref("messageStyle", style)
}

// MessageStyle returns the message list style from tui.json. A missing file
// or key means the default; any other value is an error naming the accepted
// values (the caller falls back to the default and tells the user).
func MessageStyle() (string, error) {
	path, err := prefsPath()
	if err != nil {
		return DefaultMessageStyle, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultMessageStyle, nil
	}
	if err != nil {
		return DefaultMessageStyle, err
	}
	var prefs struct {
		MessageStyle *string
	}
	if err = json.Unmarshal(data, &prefs); err != nil {
		return DefaultMessageStyle, fmt.Errorf("tui.json: %w", err)
	}
	if prefs.MessageStyle == nil {
		return DefaultMessageStyle, nil
	}
	if v := strings.ToLower(strings.TrimSpace(*prefs.MessageStyle)); validMessageStyle(v) {
		return v, nil
	}
	return DefaultMessageStyle, fmt.Errorf("tui.json: messageStyle must be \"style1\", \"style2\" or \"style3\", not %q", *prefs.MessageStyle)
}

// RouteThinking returns only explicit choices, never automatic fallbacks.
func RouteThinking() (map[string]string, error) {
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
	var prefs struct {
		RouteThinking map[string]string `json:"routeThinking"`
	}
	if err := json.Unmarshal(data, &prefs); err != nil {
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

// savePref replaces one top-level key of tui.json (case-insensitively, the
// way encoding/json reads it) and writes the file atomically.
func savePref(key string, value any) error {
	return savePrefs(map[string]any{key: value})
}

// savePrefs replaces several top-level keys in one atomic file replacement.
func savePrefs(values map[string]any) error {
	path, err := prefsPath()
	if err != nil {
		return err
	}
	prefs := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		if err = json.Unmarshal(data, &prefs); err != nil {
			return fmt.Errorf("tui.json: %w", err)
		}
		if prefs == nil { // JSON null is not a preferences object
			return errors.New("tui.json: expected an object")
		}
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
	tmp, err := os.CreateTemp(filepath.Dir(path), "tui.json.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(append(out, '\n'))
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// DefaultSidebarPosition: Mogu puts the sidebar on the left unless
// tui.json says "sidebarPosition": "right".
const DefaultSidebarPosition = "left"

// SidebarPosition returns "left" or "right" from the "sidebarPosition"
// preference in tui.json. A missing file or key means the default; any other
// value is an error naming the accepted values (the caller falls back to the
// default and tells the user).
func SidebarPosition() (string, error) {
	path, err := prefsPath()
	if err != nil {
		return DefaultSidebarPosition, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultSidebarPosition, nil
	}
	if err != nil {
		return DefaultSidebarPosition, err
	}
	var prefs struct {
		SidebarPosition *string
	}
	if err = json.Unmarshal(data, &prefs); err != nil {
		return DefaultSidebarPosition, fmt.Errorf("tui.json: %w", err)
	}
	if prefs.SidebarPosition == nil {
		return DefaultSidebarPosition, nil
	}
	switch v := strings.ToLower(strings.TrimSpace(*prefs.SidebarPosition)); v {
	case "left", "right":
		return v, nil
	}
	return DefaultSidebarPosition, fmt.Errorf("tui.json: sidebarPosition must be \"left\" or \"right\", not %q", *prefs.SidebarPosition)
}
