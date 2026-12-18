package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

// maxConfigBytes bounds mogud.json.
const maxConfigBytes = 64 << 10

// FileConfig is the optional <state-dir>/mogud.json. Command-line flags
// take precedence over it; it takes precedence over the defaults.
//
//	{
//	  "listen": ["127.0.0.1:8765", "192.168.1.5:8765"],
//	  "publicUrl": "ws://192.168.1.5:8765/ws",
//	  "webUrl": "http://192.168.1.5:8080/"
//	}
type FileConfig struct {
	TrustAll           bool     `json:"trustAll,omitempty"`
	TrustedDirectories []string `json:"trustedDirectories,omitempty"`
	// Listen: the daemon's listen addresses (as --listen).
	Listen listenList `json:"listen,omitempty"`
	// PublicURL and WebURL: defaults of "mogud --pair --public-url/--web-url".
	PublicURL      string          `json:"publicUrl,omitempty"`
	WebURL         string          `json:"webUrl,omitempty"`
	Backends       []BackendConfig `json:"backends,omitempty"`
	DefaultBackend string          `json:"defaultBackend,omitempty"`
	Handoff        struct {
		MaxBytes *int `json:"maxBytes,omitempty"`
	} `json:"handoff,omitempty"`
	Plugins   []string `json:"plugins,omitempty"`
	PlanUsage *bool    `json:"planUsage,omitempty"`

	legacyPlugins  []string // original list when it contains quota IDs
	legacyPlanOnly bool     // planUsage was the sole quota plugin, without an explicit switch

	// PluginHTTPProxy sends plugin HTTP through this proxy (notify.ParseProxy).
	PluginHTTPProxy string `json:"pluginHttpProxy,omitempty"`
}

// listenList accepts an array of addresses or one comma-separated string.
type listenList []string

func (l *listenList) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*l = listenList{s}
		return nil
	}
	var a []string
	if err := json.Unmarshal(b, &a); err != nil {
		return errors.New(`"listen" must be a string or an array of strings`)
	}
	*l = a
	return nil
}

// Reject null or ambiguous duplicate keys (including case aliases accepted
// by encoding/json). Otherwise an explicit disabled list could silently be
// replaced by nil, activating automatic backend discovery.
func configShape(d *json.Decoder, depth int) error {
	if depth > 8 {
		return errors.New("config nested too deeply")
	}
	v, err := d.Token()
	if err != nil {
		return err
	}
	if v == nil {
		return errors.New("config values cannot be null")
	}
	if depth == 0 && v != json.Delim('{') {
		return errors.New("expected JSON object")
	}
	object := v == json.Delim('{')
	if !object && v != json.Delim('[') {
		return nil
	}
	seen := map[string]bool{}
	for d.More() {
		if object {
			key, err := d.Token()
			if err != nil {
				return err
			}
			k, ok := key.(string)
			if !ok {
				return errors.New("expected config key")
			}
			// Top-level field names are ASCII. Reject Unicode aliases (e.g.
			// long s) that encoding/json folds differently from ToLower.
			if depth == 0 && len(k) != utf8.RuneCountInString(k) {
				return errors.New("invalid config key")
			}
			k = strings.ToLower(k)
			if seen[k] {
				return errors.New("duplicate config key: " + k)
			}
			seen[k] = true
		}
		if err := configShape(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

func legacyQuotaID(id string) bool { return id == "quota" || id == "planUsage" }

// These two IDs used to select the quota example. Never pass them to
// plugin discovery, doctor or Lua, even when explicitly disabled.
func splitQuotaIDs(ids []string) ([]string, bool) {
	plugins := slices.DeleteFunc(slices.Clone(ids), legacyQuotaID)
	return plugins, len(plugins) != len(ids)
}

func (c FileConfig) quotaEnabled() bool { return c.PlanUsage != nil && *c.PlanUsage }

// LoadConfig reads the same bounded, private configuration at startup and
// when deciding an approval or reloading plugins. Only trust is read per approval.
func LoadConfig(dir string) (FileConfig, error) {
	path := filepath.Join(dir, proto.DaemonConfigFile)
	data, err := readConfigData(path)
	if err != nil {
		return FileConfig{}, err
	}
	return decodeConfig(path, data)
}

// The caller holds the mogud.json lock. Change just one list, retaining the
// original key spelling and all other fields (including explicit empty lists).
func writeConfigList(path string, data []byte, key string, values []string, valid func(FileConfig) bool) error {
	return writeConfigFields(path, data, map[string]any{key: values}, valid)
}

// Commit a legacy list upgrade and its explicit switch in one rename.
func writeConfigFields(path string, data []byte, changes map[string]any, valid func(FileConfig) bool) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key, value := range changes {
		for k := range fields {
			if strings.EqualFold(k, key) {
				key = k
				break
			}
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		fields[key] = raw
	}
	out, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if len(out) > maxConfigBytes {
		return errors.New("updated mogud.json exceeds 64 KiB")
	}
	check, err := decodeConfig(path, out)
	if err != nil {
		return errors.New("updated mogud.json is invalid")
	}
	if now, err := readConfigData(path); err != nil || !bytes.Equal(data, now) || !valid(check) {
		return errors.New("configuration or directory changed")
	}
	return statefile.WriteOptions{Pattern: ".mogud-*.json", ExactMode: true}.Write(path, out)
}

func readConfigData(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return []byte("{}"), nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if os.Getuid() < 0 || !st.Mode().IsRegular() || !ownedByUser(st) || st.Mode().Perm()&0o022 != 0 || st.Size() > maxConfigBytes {
		return nil, fmt.Errorf("%s: must be a regular file owned by this user, not writable by others, at most 64 KiB", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil || !os.SameFile(st, now) || now.Mode().Perm()&0022 != 0 || !ownedByUser(now) {
		return nil, fmt.Errorf("%s: config changed during read", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil || len(data) > maxConfigBytes {
		return nil, fmt.Errorf("%s: cannot read bounded config", path)
	}
	return data, nil
}

func decodeConfig(path string, data []byte) (FileConfig, error) {
	var c FileConfig
	if !utf8.Valid(data) {
		return c, fmt.Errorf("%s: invalid UTF-8", path)
	}
	if err := configShape(json.NewDecoder(bytes.NewReader(data)), 0); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return FileConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return FileConfig{}, fmt.Errorf("%s: unexpected data after the JSON object", path)
	}
	if b := c.Handoff.MaxBytes; b != nil && (*b < 1 || *b > 16<<20) {
		return c, fmt.Errorf("%s: handoff.maxBytes must be positive and within the protocol frame limit", path)
	}
	for _, dir := range c.TrustedDirectories {
		if !validTrustPath(dir) {
			return c, fmt.Errorf("%s: trustedDirectories requires clean absolute paths", path)
		}
	}
	if err := plugin.ValidateIDs(c.Plugins); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	c.legacyPlanOnly = c.PlanUsage == nil && slices.Contains(c.Plugins, "planUsage") && !slices.Contains(c.Plugins, "quota")
	if ids, legacy := splitQuotaIDs(c.Plugins); legacy {
		c.legacyPlugins, c.Plugins = c.Plugins, ids
		if c.PlanUsage == nil {
			c.PlanUsage = new(true)
		}
	}
	if _, err := notify.ParseProxy(c.PluginHTTPProxy); err != nil {
		return c, fmt.Errorf("%s: pluginHttpProxy: %w", path, err)
	}
	return c, nil
}
