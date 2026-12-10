package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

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
	PublicURL string `json:"publicUrl,omitempty"`
	WebURL    string `json:"webUrl,omitempty"`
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
	data, err := os.ReadFile(path)
	if err != nil {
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
	return c, nil
}
