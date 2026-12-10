package main

import (
	"bytes"
	"fmt"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/yaocccc/mogu/internal/proto"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDoesNotOpenSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mogu_dev_mainCheckCredential0001" {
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
	e := run([]string{"--url", "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws", "--token", "mogu_dev_mainCheckCredential0001", "--check"}, &out, &log)
	if e != nil || !strings.Contains(out.String(), `"hostname":"fixture"`) {
		t.Fatal(e, out.String())
	}
}
func TestUnavailableFailsBeforeTerminal(t *testing.T) {
	t.Setenv(proto.EnvURL, "")
	t.Setenv(proto.EnvToken, "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	state := t.TempDir()
	t.Setenv(proto.EnvStateDir, state)
	expect := func(want string) {
		t.Helper()
		for _, args := range [][]string{nil, {"--check"}} {
			var out bytes.Buffer
			if err := run(args, &out, &out); err == nil || !strings.Contains(err.Error(), want) || out.Len() != 0 {
				t.Fatal(args, err, out.String())
			}
		}
	}
	// Without a preference the client locale decides the language.
	t.Setenv("LANG", "zh_CN.UTF-8")
	expect("请先在另一个终端启动 mogud")
	t.Setenv("LANG", "en_US.UTF-8")
	expect("start mogud in another terminal first")
	// A saved preference wins over the locale.
	if err := os.WriteFile(filepath.Join(state, "tui.json"), []byte(`{"language":"zh"}`), 0600); err != nil {
		t.Fatal(err)
	}
	expect("请先在另一个终端启动 mogud")
}
