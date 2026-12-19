package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// Exercise the real encrypted request sequence. Even with send options set,
// looking up a receipt must never create a session or submit another input.
func TestOperationReceipts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lookup  bool
		wantErr bool
		methods string
	}{
		{"wrong protocol", false, true, "daemon.info"},
		{"unknown", true, false, "daemon.info operations.get sessions.live"},
		{"not found", true, true, "daemon.info operations.get"},
		{"wrong receipt", true, true, "daemon.info operations.get"},
		{"lost create", false, true, "daemon.info session.new"},
		{"changed route", false, true, "daemon.info session.new session.subscribe"},
		{"lost submit", false, true, "daemon.info session.new session.subscribe session.submit"},
		{"submit unknown", false, false, "daemon.info session.new session.subscribe session.submit sessions.live"},
		{"accepted", false, false, "daemon.info session.new session.subscribe session.submit sessions.live"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			methods := make(chan []string, 1)
			srv := respond(t, "ok", func(c *secureConn) {
				var seen []string
				defer func() { methods <- seen }()
				var creationID string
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
						version := 2
						if tc.name == "wrong protocol" {
							version = 1
						}
						resp["result"] = map[string]any{"protocol": version, "defaultCwd": "/work", "features": []string{}}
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
					case "session.new":
						creationID, _ = p["creationId"].(string)
						if creationID == "" || p["routeId"] != "chosen" || p["cwd"] != "/work" || len(p) != 3 {
							t.Error("invalid creation", p)
						}
						if tc.name == "lost create" {
							return
						}
						resp["result"] = map[string]any{"session": map[string]string{"session": "handle", "logicalId": "logical"}}
					case "session.subscribe":
						if budget, _ := p["maxBytes"].(float64); budget <= 0 || p["session"] != "handle" {
							t.Error("invalid subscription", p)
						}
						route := "chosen"
						if tc.name == "changed route" {
							route = "other"
						}
						resp["result"] = map[string]any{"meta": map[string]any{"session": "handle", "logicalId": "logical", "selectedRoute": route, "selectionVersion": 7}}
					case "session.submit":
						id, _ := p["operationId"].(string)
						if id == "" || id == creationID || p["session"] != "handle" || p["expectedSelectionVersion"] != float64(7) || p["routeId"] != "chosen" || p["intent"] != "next" || p["text"] != "hello" {
							t.Error("invalid submission", p)
						}
						if tc.name == "lost submit" {
							return
						}
						state := "accepted"
						if tc.name == "submit unknown" {
							state = "unknown"
						}
						resp["result"] = map[string]string{"operationId": id, "logicalId": "logical", "state": state}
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
