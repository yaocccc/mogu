package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// plain carries JSON as text frames so this test can inspect the lookup
// requests directly; the real client always uses secureConn.
type plain struct{ ws *websocket.Conn }

func (p plain) read(ctx context.Context) ([]byte, error) {
	_, b, err := p.ws.Read(ctx)
	return b, err
}

func (p plain) write(ctx context.Context, b []byte) error {
	return p.ws.Write(ctx, websocket.MessageText, b)
}

// Check the actual frames a previously disconnected client would send. No
// path (old server, rejected feature, lost operation or unknown result) writes.
func TestInspectOperation(t *testing.T) {
	const logical, routes = "logicalSessionsV1", "modelRoutesV1"
	both := []string{logical, routes}
	for _, tc := range []struct {
		name                 string
		offered, enabled     []string
		lookupFails, wantErr bool
		want                 []string
	}{
		{"legacy", nil, nil, false, true, nil},
		{"subset", both, []string{logical}, false, true, []string{"client.enableFeatures"}},
		{"unknown", both, both, false, false, []string{"client.enableFeatures", "operations.get"}},
		{"not found", both, both, true, true, []string{"client.enableFeatures", "operations.get"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			methods := make(chan []string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.CloseNow()
				var seen []string
				defer func() { methods <- seen }()
				for {
					_, b, err := ws.Read(ctx)
					if err != nil {
						return
					}
					var f frame
					if err = json.Unmarshal(b, &f); err != nil {
						t.Error(err)
						return
					}
					seen = append(seen, f.Method)
					resp := map[string]any{"id": f.ID}
					switch f.Method {
					case "client.enableFeatures":
						var p struct{ Features []string }
						if json.Unmarshal(f.Params, &p) != nil || !slices.Equal(p.Features, both) {
							t.Error("unexpected feature request")
						}
						resp["result"] = map[string]any{"features": tc.enabled}
					case "operations.get":
						var p struct {
							ID string `json:"operationId"`
						}
						if json.Unmarshal(f.Params, &p) != nil || p.ID != "original" {
							t.Error("lookup changed id")
						}
						if tc.lookupFails {
							resp["error"] = map[string]string{"code": "not_found", "message": "not found"}
						} else {
							resp["result"] = map[string]string{"operationId": "original", "state": "unknown"}
						}
					default:
						t.Errorf("unexpected method %q", f.Method)
						return
					}
					out, _ := json.Marshal(resp)
					if ws.Write(ctx, websocket.MessageText, out) != nil {
						return
					}
				}
			}))
			defer srv.Close()
			ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if err != nil {
				t.Fatal(err)
			}
			err = inspectOperation(ctx, &conn{m: plain{ws}}, tc.offered, "original")
			ws.CloseNow()
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			select {
			case got := <-methods:
				if !slices.Equal(got, tc.want) {
					t.Fatalf("methods: %v", got)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}
