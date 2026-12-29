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

// Keep success and error replies byte-for-byte compatible with proto.Frame.
func TestReplyMatchesFrameEncoding(t *testing.T) {
	page := proto.SessionHistoryPage{Revision: 7, Items: []view.Item{{
		ID: "t", Role: "tool", Text: "<&>\u2028\n", Details: json.RawMessage(` { "a": "x<y" } `),
	}}}
	refused := &proto.Error{Code: proto.CodeBusy, Message: "busy", NotDelivered: true}
	for _, c := range []struct {
		id   uint64
		v    any
		err  error
		want proto.Frame
	}{
		{1, page, nil, proto.Frame{ID: 1, Result: marshal(page)}},
		{0, nil, nil, proto.Frame{Result: json.RawMessage(`{}`)}},
		{2, (*proto.Snapshot)(nil), nil, proto.Frame{ID: 2, Result: json.RawMessage(`null`)}},
		{3, json.RawMessage(`{`), nil, proto.Frame{ID: 3, Error: &proto.Error{Code: proto.CodeInternal, Message: "cannot encode daemon result"}}},
		{4, math.NaN(), refused, proto.Frame{ID: 4, Error: refused}},
	} {
		want, got := marshal(c.want), replyMessage(c.id, c.v, c.err).data
		require.Thatf(t, bytes.Equal(got, want), "reply %d: got %q, want %q", c.id, got, want)
	}
}

func BenchmarkReplyMessage(b *testing.B) {
	page := proto.SessionHistoryPage{Items: []view.Item{{ID: "a", Role: "assistant", Text: strings.Repeat("x", 256<<10)}}}
	for _, c := range []struct {
		name string
		v    any
	}{{"empty", nil}, {"history", page}} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				replyMessage(42, c.v, nil)
			}
		})
	}
}
