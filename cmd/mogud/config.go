package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/notify"
	"github.com/yaocccc/mogu/internal/proto"
)

// maxConfigBytes bounds mogud.json.
const maxConfigBytes = 64 << 10

// daemonConfig is the optional <state-dir>/mogud.json. Command-line flags
// take precedence over it; it takes precedence over the defaults.
//
//	{
//	  "listen": ["127.0.0.1:8765", "192.168.1.5:8765"],
//	  "publicUrl": "ws://192.168.1.5:8765/ws",
//	  "webUrl": "http://192.168.1.5:8080/"
//	}
type daemonConfig struct {
	// Listen: the daemon's listen addresses (as --listen).
	Listen listenList `json:"listen,omitempty"`
	// PublicURL and WebURL: defaults of "mogud --pair --public-url/--web-url".
	PublicURL      string                 `json:"publicUrl,omitempty"`
	WebURL         string                 `json:"webUrl,omitempty"`
	Backends       []daemon.BackendConfig `json:"backends,omitempty"`
	DefaultBackend string                 `json:"defaultBackend,omitempty"`
	Handoff        struct {
		MaxBytes *int `json:"maxBytes,omitempty"`
	} `json:"handoff,omitempty"`
	// Notify: optional notification targets (notify.webhook).
	Notify notify.Config `json:"notify,omitempty"`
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

// loadConfig reads dir/mogud.json. A missing file is an empty configuration.
// The file must be a regular file of this user that others cannot write
// (not a symlink); unknown fields, trailing data and malformed JSON are
// errors naming the file.
func loadConfig(dir string) (daemonConfig, error) {
	var c daemonConfig
	path := filepath.Join(dir, proto.DaemonConfigFile)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if !st.Mode().IsRegular() || !ownedByUs(st) || st.Mode().Perm()&0o022 != 0 || st.Size() > maxConfigBytes {
		return c, fmt.Errorf("%s: must be a regular file owned by this user, not writable by others, at most 64 KiB", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil || !os.SameFile(st, now) || now.Mode().Perm()&0022 != 0 || !ownedByUs(now) {
		return c, fmt.Errorf("%s: config changed during read", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil || len(data) > maxConfigBytes {
		return c, fmt.Errorf("%s: cannot read bounded config", path)
	}
	if err := configShape(json.NewDecoder(bytes.NewReader(data)), 0); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&c); err != nil {
		return daemonConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	if _, err = dec.Token(); err != io.EOF {
		return daemonConfig{}, fmt.Errorf("%s: unexpected data after the JSON object", path)
	}
	if b := c.Handoff.MaxBytes; b != nil && (*b < 1 || *b > 16<<20) {
		return c, fmt.Errorf("%s: handoff.maxBytes must be positive and within the protocol frame limit", path)
	}
	if err := c.Notify.Validate(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}
