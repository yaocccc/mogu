package main

import (
	"bytes"
	"fmt"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/yaocccc/mogu/internal/proto"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckDoesNotOpenSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			http.Error(w, "bad token", 401)
			return
		}
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer c.CloseNow()
		var f proto.Frame
		if wsjson.Read(r.Context(), c, &f) != nil {
			return
		}
		if f.Method != proto.MethodDaemonInfo {
			t.Errorf("unexpected method %s", f.Method)
			return
		}
		wsjson.Write(r.Context(), c, proto.Frame{ID: f.ID, Result: []byte(fmt.Sprintf(`{"protocol":%d,"hostname":"fixture"}`, proto.Version))})
		if wsjson.Read(r.Context(), c, &f) == nil {
			t.Errorf("unexpected second method %s", f.Method)
		}
	}))
	defer srv.Close()
	var out, log bytes.Buffer
	e := run([]string{"--url", "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws", "--token", "fixture", "--check"}, &out, &log)
	if e != nil || !strings.Contains(out.String(), `"hostname":"fixture"`) {
		t.Fatal(e, out.String())
	}
}
func TestUnavailableFailsBeforeTerminal(t *testing.T) {
	t.Setenv(proto.EnvURL, "")
	t.Setenv(proto.EnvToken, "")
	t.Setenv(proto.EnvStateDir, t.TempDir())
	for _, args := range [][]string{nil, {"--check"}} {
		var out bytes.Buffer
		if err := run(args, &out, &out); err == nil || !strings.Contains(err.Error(), "启动 mogud") || out.Len() != 0 {
			t.Fatal(args, err, out.String())
		}
	}
}
