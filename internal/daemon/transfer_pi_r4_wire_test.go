//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestDeferredPiNegativeThenFreshTransfer(t *testing.T) {
	for _, mode := range []string{"rejected", "handled"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "mogu-e2e.")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(root) })
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			home, agent, cx, state := root+"/home", root+"/pi", root+"/cx", root+"/state"
			for _, path := range []string{home, agent, cx} {
				must(os.Mkdir(path, 0700))
			}
			for k, v := range map[string]string{"HOME": home, "PI_CODING_AGENT_DIR": agent, "CODEX_HOME": cx, "MOGU_TEST_DIR": root, "MOGU_TEST_DEFER_PI_HEADER": "1"} {
				t.Setenv(k, v)
			}
			writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": 65536}}}}})
			pb, e := filepath.Abs("testdata/handoff_pi.py")
			must(e)
			cb, e := filepath.Abs("../../tests/fake_codex_app_server.py")
			must(e)
			pd, e := pi.New(pi.Config{AgentDir: agent, Bin: pb})
			must(e)
			cd, e := codex.New(codex.Config{Home: cx, Bin: cb})
			must(e)
			reg, e := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Health: driver.Ready, Driver: cd, Capabilities: driver.Capabilities{SetModel: true}}, driver.Instance{ID: "pi", Kind: "pi", Health: driver.Ready, Driver: pd, Capabilities: driver.Capabilities{SetModel: true}})
			must(e)
			f, _ := recoveryDaemon(t, daemon.Config{Cwd: root, StateDir: state, AgentDir: agent, Pi: pb, Token: "secret", Backends: reg, NoPlanUsage: true})
			w := recoveryPeer(t, f)
			var pv proto.ModelsPreviewResult
			w.call("models.preview", map[string]string{"cwd": root}, &pv)
			cr, pr := "", ""
			for _, r := range pv.Routes {
				if r.BackendID == "cx" && r.Model == "codex-fixture" {
					cr = r.RouteID
				}
				if r.BackendID == "pi" && r.Model == "fixture-model" {
					pr = r.RouteID
				}
			}
			var opened proto.SessionOpened
			w.call("session.new", map[string]string{"creationId": "cx-source", "routeId": cr, "cwd": root}, &opened)
			h := opened.Session.Session
			v := w.snapshot(h).Meta.SelectionVersion
			var op proto.OperationStatus
			send := func(id, route, body string) {
				w.call("session.submit", map[string]any{"session": h, "operationId": id, "routeId": route, "text": body, "intent": "next", "expectedSelectionVersion": v}, &op)
			}
			poll := func(id string) {
				waitFor(t, 5*time.Second, id, func() bool {
					w.call("operations.get", map[string]string{"operationId": id}, &op)
					return op.State == "completed"
				})
			}
			const pw = "fixturePW42"
			const source = "curl -u alice:" + pw + " -ualice:" + pw + " --user alice:" + pw + " --user=alice:" + pw + " https://alice:" + pw + "@example.test/path\nshow -u plain someone@example.test"
			send("source", cr, source)
			poll("source")
			var sel proto.SelectionResult
			w.call("session.selectRoute", map[string]any{"session": h, "routeId": pr, "expectedSelectionVersion": v}, &sel)
			v = sel.SelectionVersion
			negative := "/fixture-" + mode
			send("negative", pr, negative)
			send("negative", pr, negative)
			want := "completed"
			if mode == "rejected" {
				want = "failed"
			}
			if op.State != want {
				t.Fatal(op)
			}
			send("real", pr, "fresh input")
			if op.State != "accepted" {
				t.Fatal(op)
			}
			poll("real")
			send("real", pr, "fresh input")
			idx, e := catalog.Open(state)
			must(e)
			defer idx.Close()
			ts, e := idx.Transfers(t.Context(), opened.Session.LogicalID)
			must(e)
			if len(ts) != 2 || ts[0].Target == ts[1].Target || ts[1].State != "verified" {
				t.Fatal("candidate not retired")
			}
			files, e := filepath.Glob(filepath.Join(agent, "sessions", "*", "*.jsonl"))
			must(e)
			prompts := 0
			for _, p := range files {
				raw, e := os.ReadFile(p)
				must(e)
				for _, line := range bytes.Split(raw, []byte("\n")) {
					var row struct {
						Message struct {
							Role    string
							Content []struct{ Text string }
						}
					}
					if json.Unmarshal(line, &row) != nil || row.Message.Role != "user" {
						continue
					}
					prompts++
					body := row.Message.Content[0].Text
					if strings.Contains(body, pw) || !strings.Contains(body, "show -u plain someone@example.test") || strings.Count(body, "[redacted]") != 4 || !strings.Contains(body, "https://example.test/path") || !strings.HasSuffix(body, "fresh input") {
						t.Fatal("unsafe or incomplete actual target prompt")
					}
				}
			}
			neg, e := filepath.Glob(filepath.Join(agent, "sessions", "*", "*.negative"))
			must(e)
			if prompts != 1 || len(neg) != 1 {
				t.Fatal("duplicate or missing prompt", prompts, len(neg))
			}
			b, e := os.ReadFile(neg[0])
			must(e)
			if bytes.Count(b, []byte("\n")) != 1 {
				t.Fatal("resent negative input")
			}
			logs, e := filepath.Glob(filepath.Join(state, "sessions", "index.sqlite*"))
			must(e)
			if len(logs) == 0 {
				t.Fatal("missing index")
			}
			logs = append(logs, neg[0], filepath.Join(cx, "fixture-counts.jsonl"))
			for _, path := range logs {
				raw, e := os.ReadFile(path)
				must(e)
				if bytes.Contains(raw, []byte(pw)) {
					t.Fatal("synthetic credential in", filepath.Base(path))
				}
			}
		})
	}
}
