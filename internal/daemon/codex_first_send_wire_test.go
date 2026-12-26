//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type firstSendModelCase struct {
	name   string
	config map[string]any
	reason string
}

func TestCodexFirstSendModelCheck(t *testing.T) {
	t.Parallel()
	codexFirstSendModelCheck(t, []firstSendModelCase{
		{"slow directory", map[string]any{"modelListDelay": 0.60}, ""},
		{"directory timeout", map[string]any{"modelListDelay": 1.40}, "model_catalog_timeout"},
		{"directory error", map[string]any{"unavailable": []string{"model/list"}}, "model_catalog_unavailable"},
		{"model removed", map[string]any{"removedModel": "codex-fixture"}, "route_unavailable"},
	})
}

func codexFirstSendModelCheck(t *testing.T, cases []firstSendModelCase) {
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := codexEdgeFixture(t, func(c *daemon.Config) {
				daemon.SetConfigModelProbeBudgets(c, 500*time.Millisecond, 1200*time.Millisecond)
			}) // client has negotiated and seen the available Codex model
			path := filepath.Join(e.cxHome, "fixture.json")
			create := proto.SessionNewParams{Cwd: e.root, CreationID: "draft", RouteID: e.cx}
			writeJSON(t, path, tc.config)
			if tc.reason != "" {
				err := e.w.wait(e.w.send("session.new", create), nil)
				require.Thatf(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == tc.reason && e.cxCount(t, "create") == 0, "create: got %v, want %s before thread/start", err, tc.reason)
			}
			cfg := map[string]any{"remoteControlStatus": true}
			if tc.reason == "" {
				cfg["modelListDelay"] = tc.config["modelListDelay"]
			}
			writeJSON(t, path, cfg)
			opened := callResult[proto.SessionOpened](e.w, "session.new", create)
			h := opened.Session.Session
			e.w.snapshot(h)
			writeJSON(t, path, tc.config)
			p := proto.SubmitParams{Session: h, OperationID: "first", RouteID: e.cx, Intent: "next", Text: "first"}
			var op proto.OperationStatus
			err := e.w.wait(e.w.send("session.submit", p), &op)
			if tc.reason != "" {
				require.Thatf(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == tc.reason && e.cxCount(t, "turn/start") == 0, "submit: got %v, want %s before turn/start", err, tc.reason)
			} else {
				require.That(t, err == nil, err)
				e.await(t, "first", "completed")
				require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1, "expected one thread and one turn")
			}
		})
	}
}
