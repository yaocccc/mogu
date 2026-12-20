package daemon

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// The single-pass envelope must keep the bytes of the former two-pass
// encoding: the payload marshaled alone, then wrapped as Frame.Data.
func TestEventMatchesFrameEncoding(t *testing.T) {
	legacy := func(name string, v any) []byte {
		data := marshal(v)
		if data == nil {
			return nil
		}
		return marshal(proto.Frame{Event: name, Data: data})
	}
	big := strings.Repeat("x<&>\u2028\"\\\n", 4<<10)
	meta := proto.SessionMeta{QueuePaused: true, SwitchState: "waiting"}
	cases := []struct {
		name string
		ev   string
		v    any
	}{
		{"delta", proto.EventSessionPatch, proto.Patch{Session: "s", Revision: 7, Deltas: []proto.ItemDelta{{Index: 3, ID: "a", Text: "<b>&"}}}},
		{"items", proto.EventSessionPatch, proto.Patch{Session: "s", Revision: 8, Items: &proto.ItemsPatch{Start: 2, Items: []view.Item{
			{ID: "t", Role: "tool", Text: big, Arguments: json.RawMessage(` { "command" : "a<b" } `), Details: json.RawMessage(`{"text":"` + strings.Repeat("y", 64<<10) + `"}`)},
			{ID: "u", Role: "user"},
		}}}},
		{"truncate", proto.EventSessionPatch, proto.Patch{Session: "s", Revision: 9, Items: &proto.ItemsPatch{Items: []view.Item{}}}},
		{"meta", proto.EventSessionPatch, proto.Patch{Session: "s", Revision: 10, Meta: &meta}},
		{"reset", proto.EventSessionPatch, proto.Patch{WindowReset: true, Session: "s", Revision: 11}},
		{"closed", proto.EventSessionClosed, proto.SessionClosed{Session: "s", Reason: "history_too_large"}},
		{"speed", proto.EventSpeedChanged, proto.SpeedState{BackendID: "main", Level: "fast", Revision: 2}},
		{"empty", proto.EventSessionsChanged, struct{}{}},
		{"nil", proto.EventSessionsChanged, nil},
		{"nilPointer", proto.EventSessionsChanged, (*proto.Patch)(nil)},
		{"raw", proto.EventPluginsChanged, json.RawMessage(" [ 1 , \"<\" ] ")},
		{"nilRaw", proto.EventPluginsChanged, json.RawMessage(nil)},
		{"noName", "", proto.SessionClosed{Session: "s"}},
		{"invalidRaw", proto.EventSessionPatch, proto.Patch{Session: "s", Items: &proto.ItemsPatch{Items: []view.Item{{ID: "t", Details: json.RawMessage(`{`)}}}}},
		{"unencodable", proto.EventSpeedChanged, math.NaN()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want, got := legacy(c.ev, c.v), event(c.ev, c.v).data
			require.Thatf(t, bytes.Equal(got, want) && (got == nil) == (want == nil), "event bytes differ:\n got %.200q\nwant %.200q", got, want)
		})
	}
}
