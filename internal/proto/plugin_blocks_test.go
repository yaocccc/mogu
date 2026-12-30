package proto

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginBlocksWire(t *testing.T) {
	for _, tc := range []struct {
		name string
		dst  any
		wire string
	}{
		{"text card", &view.PluginCard{}, `{"id":"demo.plan","title":"Tasks","text":"Pending"}`},
		{"explicit zero and unchecked", &view.PluginCard{}, `{
			"id":"demo.plan","title":"Tasks","text":"0%",
			"blocks":[{"kind":"meter","label":"Progress","percent":0},
				{"kind":"list","rows":[{"key":"task","checked":false},{"key":"note"}]}]
		}`},
		{"tool view zero epoch", &ToolViewParams{}, `{"session":"s","bindingEpoch":0,"item":"i","target":"a"}`},
		{"tool view only", &ToolViewResult{}, `{"open":{"container":"modal","title":"Tasks","blocks":[]}}`},
		{"unchanged summaries", &PluginsChanged{}, `{}`},
		{"clear summaries", &PluginsChanged{}, `{"summaries":[]}`},
		{"clear quota", &UsageFooter{}, `{}`},
		{"empty commands", &PluginCommands{}, `{"commands":[]}`},
		{"commands", &PluginCommands{}, `{"commands":["demo.show"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(tc.wire), tc.dst); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(tc.dst)
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.wire), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("wire changed from %s to %s", tc.wire, data)
			}
		})
	}
}
