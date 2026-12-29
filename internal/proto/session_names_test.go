package proto

import (
	"encoding/json"
	"testing"
)

func TestSessionNamesWire(t *testing.T) {
	for _, v := range []any{SessionInfo{}, SessionMeta{}, SessionSummary{}} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"indexName", "nativeName", "title"} {
			if string(fields[key]) != `""` {
				t.Errorf("%T: expected an empty string for %s, got %s", v, key, fields[key])
			}
		}
		if _, ok := fields["name"]; ok {
			t.Errorf("%T: unexpected combined name", v)
		}
	}
}
