package plugin

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"unicode/utf8"
)

var errPluginConfig = errors.New("invalid or unsafe plugins/config.json")

// Each VM receives only its own group from the private snapshot.
type pluginConfig map[string]map[string]any

// Fingerprint the original group, not the mutable copy exposed to Lua.
func configHash(group map[string]any) [sha256.Size]byte {
	data, _ := json.Marshal(group) // only values accepted by decodeJSONObject
	return sha256.Sum256(data)
}

func readConfig(dir string) (pluginConfig, error) {
	root, err := pluginRoot(dir)
	if err != nil {
		return pluginConfig{}, errPluginConfig
	}
	defer root.Close()
	data, err := readPluginFile(root, "config.json", true)
	if errors.Is(err, os.ErrNotExist) {
		return pluginConfig{}, nil
	}
	if err != nil {
		return pluginConfig{}, errPluginConfig
	}
	obj := decodeJSONObject(data, maxJSONDepth+1) // one extra level for plugin IDs
	if obj == nil {
		return pluginConfig{}, errPluginConfig
	}
	cfg := make(pluginConfig, len(obj))
	for id, raw := range obj {
		group, ok := raw.(map[string]any)
		if !ok || !validID.MatchString(id) {
			return pluginConfig{}, errPluginConfig
		}
		cfg[id] = group
	}
	return cfg, nil
}

// decodeJSONObject accepts only objects that can be copied into plain Lua tables.
func decodeJSONObject(data []byte, maxDepth int) map[string]any {
	if !utf8.Valid(data) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	obj, _ := jsonValue(d, maxDepth).(map[string]any)
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	return obj
}

// Token decoding lets us reject duplicate keys (including escaped aliases)
// at every level. nil denotes invalid input; JSON null has no Lua value.
func jsonValue(d *json.Decoder, remaining int) any {
	if remaining < 0 {
		return nil
	}
	t, err := d.Token()
	if err != nil {
		return nil
	}
	switch t {
	case json.Delim('{'):
		obj := make(map[string]any)
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || obj[name] != nil {
				return nil
			}
			obj[name] = jsonValue(d, remaining-1)
			if obj[name] == nil {
				return nil
			}
		}
		if end, err := d.Token(); err == nil && end == json.Delim('}') {
			return obj
		}
	case json.Delim('['):
		var arr []any
		for d.More() {
			value := jsonValue(d, remaining-1)
			if value == nil {
				return nil
			}
			arr = append(arr, value)
		}
		if end, err := d.Token(); err == nil && end == json.Delim(']') {
			return arr
		}
	default:
		if n, ok := t.(json.Number); ok {
			if _, err := n.Float64(); err != nil {
				return nil
			}
		}
		return t
	}
	return nil
}
