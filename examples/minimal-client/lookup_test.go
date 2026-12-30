package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// Check the encrypted v2 requests. Even with unrelated environment variables
// set, the client must only inspect the original operation and list sessions.
func TestOperationReceipts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lookup  bool
		wantErr bool
		methods string
	}{
		{"wrong protocol", true, true, "daemon.info"},
		{"list only", false, false, "daemon.info sessions.live"},
		{"unknown", true, false, "daemon.info operations.get sessions.live"},
		{"not found", true, true, "daemon.info operations.get"},
		{"wrong receipt", true, true, "daemon.info operations.get"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			methods := make(chan []string, 1)
			srv := respond(t, "ok", func(c *secureConn) {
				var seen []string
				defer func() { methods <- seen }()
				for {
					data, err := c.read(t.Context())
					if err != nil {
						return
					}
					var f frame
					var p map[string]any
					if json.Unmarshal(data, &f) != nil || json.Unmarshal(f.Params, &p) != nil {
						t.Error("invalid request")
						return
					}
					seen = append(seen, f.Method)
					resp := map[string]any{"id": f.ID}
					switch f.Method {
					case "daemon.info":
						version := 17
						if tc.name == "wrong protocol" {
							version = 15
						}
						resp["result"] = map[string]any{"protocol": version, "features": []string{}}
					case "operations.get":
						if p["operationId"] != "original" {
							t.Error("lookup changed id")
						}
						switch tc.name {
						case "not found":
							resp["error"] = map[string]string{"code": "not_found", "message": "not found"}
						case "wrong receipt":
							resp["result"] = map[string]string{"operationId": "other", "state": "accepted"}
						default:
							resp["result"] = map[string]string{"operationId": "original", "logicalId": "logical", "state": "unknown"}
						}
					case "sessions.live":
						resp["result"] = map[string]any{"sessions": []any{}}
					default:
						t.Errorf("unexpected method %q", f.Method)
						return
					}
					out, _ := json.Marshal(resp)
					if c.write(t.Context(), out) != nil {
						return
					}
				}
			})
			defer srv.Close()
			t.Setenv("MOGU_URL", "ws"+strings.TrimPrefix(srv.URL, "http"))
			t.Setenv("MOGU_TOKEN", testCredential)
			t.Setenv("MOGU_OPERATION_ID", "")
			if tc.lookup {
				t.Setenv("MOGU_OPERATION_ID", "original")
			}
			t.Setenv("MOGU_PROMPT", "hello")
			t.Setenv("MOGU_ROUTE_ID", "chosen")
			err := run()
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			select {
			case got := <-methods:
				if !slices.Equal(got, strings.Fields(tc.methods)) {
					t.Fatalf("methods: %v", got)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("request sequence did not complete")
			}
		})
	}
}
