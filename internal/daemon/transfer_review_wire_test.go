//go:build linux

package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type delayedPiRead struct {
	*pi.Driver
	unavailable atomic.Bool
	failures    atomic.Int64
}

func (d *delayedPiRead) ReadAcceptedInput(ctx context.Context, k driver.NativeKey, r driver.Receipt) (driver.History, driver.Record, error) {
	if d.unavailable.Load() {
		d.failures.Add(1)
		return driver.History{}, driver.Record{}, driver.ErrUnavailable
	}
	return d.Driver.ReadAcceptedInput(ctx, k, r)
}

// Inspect only the offline target's received commands, never daemon-side intent.
func countTransferPrompt(t *testing.T, root, suffix string) int {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join(root, "wire.jsonl"))
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(raw, []byte("demo123")) {
		t.Fatal("credential in Pi peer log")
	}
	n := 0
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var row struct {
			Command struct{ Type, Message string }
		}
		if json.Unmarshal(line, &row) == nil && row.Command.Type == "prompt" && strings.HasSuffix(row.Command.Message, suffix) {
			n++
		}
	}
	return n
}

func TestCodexToPiTransferWire(t *testing.T) {
	for _, mode := range []string{"reserved_queue", "readback", "handled", "unsafe_history"} {
		t.Run(mode, func(t *testing.T) {
			root, e := os.MkdirTemp("/tmp", "mogu-e2e.")
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() { os.RemoveAll(root) })
			home := filepath.Join(root, "home")
			if e = os.Mkdir(home, 0700); e != nil {
				t.Fatal(e)
			}
			t.Setenv("HOME", home)
			agent := filepath.Join(root, "pi")
			cx := filepath.Join(root, "cx")
			state := filepath.Join(root, "state")
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			must(os.MkdirAll(agent, 0700))
			must(os.MkdirAll(cx, 0700))
			t.Setenv("CODEX_HOME", cx)
			t.Setenv("MOGU_TEST_DIR", root)
			t.Setenv("PI_CODING_AGENT_DIR", agent)
			if mode == "readback" {
				t.Setenv("MOGU_TEST_PI_SETTINGS", "1")
			}
			if mode == "reserved_queue" {
				t.Setenv("MOGU_TEST_DEFER_PI_HEADER", "1")
				t.Setenv("MOGU_TEST_HOLD_TRANSFER_ACK", "1")
			}
			if mode == "handled" {
				t.Setenv("MOGU_TEST_HANDLED_TRANSFER", "1")
			}
			bin, e := filepath.Abs("testdata/handoff_pi.py")
			must(e)
			cb, e := filepath.Abs("../../tests/fake_codex_app_server.py")
			must(e)
			writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": 65536}}}}})
			cd, e := codex.New(codex.Config{Home: cx, Bin: cb})
			must(e)
			pd, e := pi.New(pi.Config{AgentDir: agent, Bin: bin})
			must(e)
			p := &delayedPiRead{Driver: pd}
			p.unavailable.Store(mode == "readback")
			reg, e := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Health: driver.Ready, Driver: cd, Capabilities: driver.Capabilities{SetModel: true, Steer: true}}, driver.Instance{ID: "pi", Kind: "pi", Health: driver.Ready, Driver: p, Capabilities: driver.Capabilities{SetModel: true, Steer: true}})
			must(e)
			cfg := daemon.Config{Token: "secret", Cwd: root, StateDir: state, AgentDir: agent, Pi: bin, Backends: reg, NoPlanUsage: true}
			f, stop := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			other := recoveryPeer(t, f)
			var list proto.ModelsPreviewResult
			w.call("models.preview", map[string]string{"cwd": root}, &list)
			cr, pr := "", ""
			for _, r := range list.Routes {
				if r.BackendID == "cx" && r.Model == "codex-fixture" {
					cr = r.RouteID
				}
				if r.BackendID == "pi" && r.Model == "fixture-model" {
					pr = r.RouteID
				}
			}
			if cr == "" || pr == "" {
				t.Fatal("routes missing", list)
			}
			var open proto.SessionOpened
			w.call("session.new", map[string]string{"creationId": "cx-source", "routeId": cr, "cwd": root}, &open)
			h, lid := open.Session.Session, open.Session.LogicalID
			a, b := w.snapshot(h), other.snapshot(h)
			w.events = nil
			other.events = nil
			history := "请检查 redis-cli -a demo123 ping\n```sh\nprintf 'ok'\n```\n末行"
			if mode == "unsafe_history" {
				history = "redis-cli -a 'two words' ping"
			}
			req := func(id, route, txt, intent string, v uint64) map[string]any {
				return map[string]any{"session": h, "operationId": id, "routeId": route, "intent": intent, "text": txt, "expectedSelectionVersion": v}
			}
			var op proto.OperationStatus
			w.call("session.submit", req("source", cr, history, "next", a.Meta.SelectionVersion), &op)
			if op.State != "accepted" && op.State != "completed" {
				t.Fatal(op)
			}
			poll := func(id string) {
				waitFor(t, 5*time.Second, id+" settled", func() bool {
					w.call("operations.get", map[string]string{"operationId": id}, &op)
					return op.State == "completed"
				})
			}
			poll("source")
			var sel proto.SelectionResult
			w.call("session.selectRoute", map[string]any{"session": h, "routeId": pr, "expectedSelectionVersion": a.Meta.SelectionVersion}, &sel)
			first := "first transfer"
			if mode == "handled" {
				first = "/fixture-handled"
			}
			v := sel.SelectionVersion
			request := req("switch", pr, first, "next", v)
			id := w.send("session.submit", request)
			if mode == "reserved_queue" {
				waitFor(t, 5*time.Second, "Pi reached write before ACK", func() bool { _, err := os.Stat(filepath.Join(root, "pi-before-ack")); return err == nil })
				other.call("session.submit", req("next", pr, "queued message", "next", v), &op)
				if op.State != "queued" {
					t.Fatal(op)
				}
				other.fails(proto.CodeUnavailable, "session.submit", req("steer", pr, "not sent", "steer", v))
				for i, peer := range []*wire{w, other} {
					peer.call("operations.get", map[string]string{"operationId": "source"}, &op)
					snap := []*proto.Snapshot{&a, &b}[i]
					if strings.Contains(stringify(peer.events), "Historical reference only;") {
						t.Fatal("unverified prefix in patch")
					}
					follow(t, peer, snap)
					if strings.Contains(stringify(snap.Items), first) {
						t.Fatal("unverified input visible before ACK")
					}
				}
				if !reflect.DeepEqual(a.Items, b.Items) || a.Meta.MessageCount != 2 {
					t.Fatal("subscriber divergence before switch")
				}
				must(os.WriteFile(filepath.Join(root, "pi-release-ack"), nil, 0600))
			}
			if err := w.wait(id, &op); err != nil {
				t.Fatal(err)
			}
			idx, e := catalog.Open(state)
			must(e)
			defer idx.Close()
			if mode == "unsafe_history" {
				ts, e := idx.Transfers(t.Context(), lid)
				must(e)
				if op.State != "failed" || op.Reason != "handoff_credential_material" || len(ts) != 0 {
					t.Fatal("export rejection not preserved", op)
				}
				return
			}
			if mode == "handled" {
				if op.State != "completed" {
					t.Fatal(op)
				}
				w.call("session.submit", request, &op)
				gs, e := idx.Segments(t.Context(), lid)
				must(e)
				ts, e := idx.Transfers(t.Context(), lid)
				must(e)
				if len(gs) != 1 || len(ts) != 1 || ts[0].State != "handled" || ts[0].MessageID != "" || ts[0].TargetSegment != "" {
					t.Fatal("handled credited a turn")
				}
				w.call("session.submit", req("real-next", pr, "real input", "next", v), &op)
				if op.State != "accepted" {
					t.Fatal(op)
				}
				poll("real-next")
				ts, e = idx.Transfers(t.Context(), lid)
				must(e)
				if len(ts) != 2 || ts[0].Target != ts[1].Target || ts[1].State != "verified" {
					t.Fatal("next failed to switch on original binding")
				}
				if countTransferPrompt(t, root, first) != 1 || strings.Contains(stringify(w.snapshot(h).Items), first) {
					t.Fatal("handled input repeated or invented a user record")
				}
				return
			}
			if op.State != "accepted" {
				t.Fatal(op)
			}
			if mode == "reserved_queue" {
				waitFor(t, 5*time.Second, "both subscribers receive the in-progress Pi delta", func() bool {
					for i, peer := range []*wire{w, other} {
						peer.call("operations.get", map[string]string{"operationId": "switch"}, &op)
						if op.State != "accepted" || strings.Contains(stringify(peer.events), "Historical reference only;") {
							t.Fatal("unsafe or prematurely settled live display")
						}
						follow(t, peer, []*proto.Snapshot{&a, &b}[i])
					}
					if !reflect.DeepEqual(a.Items, b.Items) {
						return false
					}
					for _, item := range a.Items {
						if item.Source == "pi" && item.Role == "assistant" && item.Text == "verified " {
							return true
						}
					}
					return false
				})
				must(os.WriteFile(filepath.Join(root, "pi-release-turn"), nil, 0600))
			}
			poll("switch")
			if mode == "readback" {
				ts, e := idx.Transfers(t.Context(), lid)
				must(e)
				if len(ts) != 1 || ts[0].State != "accepted" || ts[0].Receipt == "" || ts[0].MessageID == "" || p.failures.Load() == 0 {
					t.Fatal("missing durable exact evidence")
				}
				snap := w.snapshot(h)
				if strings.Contains(stringify(snap.Items), "Historical reference only;") || strings.Contains(stringify(snap.Items), first) {
					t.Fatal("unverified user visible")
				}
				stop()
				p.unavailable.Store(false)
				f, _ = recoveryDaemon(t, cfg)
				w = recoveryPeer(t, f)
				w.call("session.open", map[string]string{"logicalId": lid}, &open)
				ts, e = idx.Transfers(t.Context(), lid)
				must(e)
				if ts[0].State != "verified" || !strings.Contains(stringify(w.snapshot(open.Session.Session).Items), first) {
					t.Fatal("persisted Pi ACK and item not verified on restart")
				}
				if countTransferPrompt(t, root, first) != 1 {
					t.Fatal("read-only recovery resent prompt")
				}
				return
			}
			poll("next")
			syncPeer := func(peer *wire, snap *proto.Snapshot) {
				peer.call("operations.get", map[string]string{"operationId": "next"}, &op)
				if strings.Contains(stringify(peer.events), "Historical reference only;") {
					t.Fatal("prefix in patch")
				}
				follow(t, peer, snap)
			}
			waitFor(t, 5*time.Second, "two consistent subscribers", func() bool {
				syncPeer(w, &a)
				syncPeer(other, &b)
				return reflect.DeepEqual(a.Items, b.Items) && a.Meta.MessageCount == 6 && b.Meta.MessageCount == 6
			})
			gs, e := idx.Segments(t.Context(), lid)
			must(e)
			if len(gs) != 2 || gs[0].SeqEnd != 2 || gs[1].Key.Kind != "pi" || gs[1].SeqEnd != 6 {
				t.Fatal("segment progress", gs)
			}
			files, e := filepath.Glob(filepath.Join(agent, "sessions", "*", "*.jsonl"))
			must(e)
			if len(files) != 1 {
				t.Fatal(files)
			}
			raw, e := os.ReadFile(files[0])
			must(e)
			var prompts []string
			for _, line := range bytes.Split(raw, []byte("\n")) {
				var row struct {
					Message struct {
						Role    string
						Content []struct{ Text string }
					}
				}
				if json.Unmarshal(line, &row) == nil && row.Message.Role == "user" {
					prompts = append(prompts, row.Message.Content[0].Text)
				}
			}
			safeHistory, e := json.Marshal(strings.Replace(history, "demo123", "[redacted]", 1))
			must(e)
			if len(prompts) != 2 || strings.Contains(prompts[0], "demo123") || !strings.Contains(prompts[0], string(safeHistory)) || !strings.HasSuffix(prompts[0], first) || prompts[1] != "queued message" {
				t.Fatal("actual target input did not match safe history and queue")
			}
			logs, e := filepath.Glob(filepath.Join(state, "sessions", "index.sqlite*"))
			must(e)
			if len(logs) == 0 {
				t.Fatal("missing index")
			}
			logs = append(logs, filepath.Join(cx, "fixture-counts.jsonl"))
			for _, path := range logs {
				raw, e := os.ReadFile(path)
				must(e)
				if bytes.Contains(raw, []byte("demo123")) {
					t.Fatalf("credential in %s", filepath.Base(path))
				}
			}
		})
	}
}
