package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
)

func TestCollectTitle(t *testing.T) {
	item := func(thread, turn, response string) rpc.Event {
		params, err := json.Marshal(map[string]any{
			"threadId": thread, "turnId": turn, "item": map[string]string{"type": "agentMessage", "text": response},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rpc.Event{Method: "item/completed", Params: params}
	}
	for _, tc := range []struct{ response, status, want string }{
		{`{"title":"“修复\n标题。”"}`, "completed", "修复 标题"},
		{`{"title":"` + strings.Repeat("名", 40) + `"}`, "completed", strings.Repeat("名", 36)},
		{`{"title":"ok"}`, "failed", ""},
		{`{"title":" \t "}`, "completed", ""},
		{`{"title":"ok","title":"bad"}`, "completed", ""},
		{`{"title":"ok","other":"bad"}`, "completed", ""},
		{`{"title":"ok"}` + strings.Repeat(" ", 8192), "completed", ""},
	} {
		events := make(chan rpc.Event, 4)
		events <- item("tmp", "ack", tc.response)
		events <- item("other", "ack", `{"title":"wrong thread"}`)
		events <- item("tmp", "other", `{"title":"wrong turn"}`)
		events <- rpc.Event{Method: "turn/completed", Params: []byte(`{"threadId":"tmp","turn":{"id":"ack","status":"` + tc.status + `"}}`)}
		close(events)
		if got := collectTitle(t.Context(), events, "tmp", "ack"); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := collectTitle(ctx, nil, "tmp", "ack"); got != "" {
		t.Fatal("accepted a canceled title")
	}
}
