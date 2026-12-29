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
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

// maxConfigBytes bounds mogud.json.
const maxConfigBytes = 64 << 10

const DefaultIdleTimeout = 2 * time.Hour

type configDuration time.Duration

func (d *configDuration) UnmarshalText(data []byte) error {
	duration, err := time.ParseDuration(string(data))
	if err != nil || duration < 0 {
		return errors.New("expected a non-negative duration such as 1h or 30m")
	}
	*d = configDuration(duration)
	return nil
}

// BackendTrustConfig holds per-backend approval-trust settings under
// mogud.json's backendTrust[<scope>]. Top-level trustAll and trustedDirectories
// apply globally with highest precedence across all opted-in backends, followed
// by backendTrust[<scope>].
type BackendTrustConfig struct {
	TrustAll           bool     `json:"trustAll,omitempty"`
	TrustedDirectories []string `json:"trustedDirectories,omitempty"`
}

// FileConfig is the optional <state-dir>/mogud.json. Command-line flags
// take precedence over it; it takes precedence over the defaults.
//
//	{
//	  "listen": ["127.0.0.1:8765", "192.168.1.5:8765"],
//	  "publicUrl": "ws://192.168.1.5:8765/ws",
//	  "webUrl": "http://192.168.1.5:8080/"
//	}
type FileConfig struct {
	TrustAll           bool                          `json:"trustAll,omitempty"`
	TrustedDirectories []string                      `json:"trustedDirectories,omitempty"`
	BackendTrust       map[string]BackendTrustConfig `json:"backendTrust,omitempty"`
	IdleTimeout        configDuration                `json:"idleTimeout,omitempty"`
	MaxIdleInstances   int                           `json:"maxIdleInstances,omitempty"`
	MinIdleDuration    configDuration                `json:"minIdleDuration,omitempty"`
	// Listen: the daemon's listen addresses (as --listen).
	Listen listenList `json:"listen,omitempty"`
	// PublicURL and WebURL: defaults of "mogud --pair --public-url/--web-url".
	PublicURL           string                     `json:"publicUrl,omitempty"`
	WebURL              string                     `json:"webUrl,omitempty"`
	LocalWebAutoConnect *bool                      `json:"localWebAutoConnect,omitempty"`
	Backends            []BackendConfig            `json:"backends,omitempty"`
	Delegates           map[string]DelegateProfile `json:"delegates,omitempty"`
	Handoff             struct {
		MaxBytes *int `json:"maxBytes,omitempty"`
	} `json:"handoff,omitempty"`
	Plugins   []string `json:"plugins,omitempty"`
	PlanUsage *bool    `json:"planUsage,omitempty"`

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
			// Config field names are ASCII. Reject Unicode aliases (e.g.
			// long s) that encoding/json folds differently from ToLower.
			if len(k) != utf8.RuneCountInString(k) {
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

var (
	errConfigLock = errors.New("could not lock mogud.json")
	errConfigRead = errors.New("invalid or unreadable mogud.json")
)

func decodeJSON(raw []byte, dst any, disallowUnknown bool) error {
	if !utf8.Valid(raw) {
		return errors.New("invalid UTF-8")
	}
	if err := configShape(json.NewDecoder(bytes.NewReader(raw)), 0); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after the JSON object")
	}
	return nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	return decodeJSON(raw, dst, true)
}

func decodeStrictObject(raw []byte) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("invalid UTF-8")
	}
	if err := configShape(json.NewDecoder(bytes.NewReader(raw)), 0); err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func withLockedConfig(stateDir string, fn func(path string, data []byte, cfg FileConfig) error) error {
	path := filepath.Join(stateDir, proto.DaemonConfigFile)
	unlock, err := statefile.LockPreferences(path + ".lock")
	if err != nil {
		return fmt.Errorf("%w: %w", errConfigLock, err)
	}
	defer unlock()
	data, err := readConfigData(path)
	if err != nil {
		return fmt.Errorf("%w: %w", errConfigRead, err)
	}
	cfg, err := decodeConfig(path, data)
	if err != nil {
		return fmt.Errorf("%w: %w", errConfigRead, err)
	}
	return fn(path, data, cfg)
}

// The caller holds the mogud.json lock. Change just one field, retaining the
// original key spelling and all other fields (including explicit empty lists).
func writeConfigField(path string, data []byte, key string, value any, valid func(FileConfig) bool) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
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
	c := FileConfig{
		IdleTimeout:      configDuration(DefaultIdleTimeout),
		MaxIdleInstances: 20,
		MinIdleDuration:  configDuration(time.Hour),
	}
	// Ignore unknown fields in mogud.json for forward/backward compatibility
	// across upgrades, while still rejecting null values and duplicate keys.
	if err := decodeJSON(data, &c, false); err != nil {
		return FileConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	for name, p := range c.Delegates {
		if !p.valid(name) {
			return c, fmt.Errorf("%s: delegates.%s requires a valid profile name, backend, model and description", path, name)
		}
		if c.Backends != nil && !slices.ContainsFunc(c.Backends, func(b BackendConfig) bool { return b.Enabled && b.ID == p.Backend }) {
			return c, fmt.Errorf("%s: delegates.%s.backend: not an enabled instance", path, name)
		}
	}
	if c.MaxIdleInstances < 0 {
		return c, fmt.Errorf("%s: maxIdleInstances must be non-negative", path)
	}
	if b := c.Handoff.MaxBytes; b != nil && (*b < 1 || *b > 16<<20) {
		return c, fmt.Errorf("%s: handoff.maxBytes must be positive and within the protocol frame limit", path)
	}
	for _, dir := range c.TrustedDirectories {
		if !validTrustPath(dir) {
			return c, fmt.Errorf("%s: trustedDirectories requires clean absolute paths", path)
		}
	}
	for scope, bt := range c.BackendTrust {
		if !validTrustScope(scope) {
			return c, fmt.Errorf("%s: backendTrust scope %q must be a lowercase backend identifier", path, scope)
		}
		for _, dir := range bt.TrustedDirectories {
			if !validTrustPath(dir) {
				return c, fmt.Errorf("%s: backendTrust.%s.trustedDirectories requires clean absolute paths", path, scope)
			}
		}
	}
	if err := plugin.ValidateIDs(c.Plugins); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	for n, b := range c.Backends {
		if _, err := validateBackendShort(b.Short); err != nil {
			return c, fmt.Errorf("%s: backends[%d].short: %w", path, n, err)
		}
	}
	if _, err := notify.ParseProxy(c.PluginHTTPProxy); err != nil {
		return c, fmt.Errorf("%s: pluginHttpProxy: %w", path, err)
	}
	return c, nil
}
