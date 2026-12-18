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
	"github.com/yaocccc/mogu/internal/require"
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
	require.NoError(t, e)
	require.That(t, !bytes.Contains(raw, []byte("demo123")), "credential in Pi peer log")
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

func codexPiTransferConfig(t *testing.T, delayed *delayedPiRead) daemon.Config {
	t.Helper()
	root, agent, cx := mixedBackendDirs(t, "pi")
	bin, cb := handoffPeerScripts(t)
	writeTransferModels(t, agent, 65536)
	cd, err := codex.New(codex.Config{Home: cx, Bin: cb})
	require.NoError(t, err)
	pd, err := pi.New(pi.Config{AgentDir: agent, Bin: bin})
	require.NoError(t, err)
	var target driver.Driver = pd
	if delayed != nil {
		delayed.Driver = pd
		target = delayed
	}
	caps := driver.Capabilities{SetModel: true, Steer: delayed != nil}
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "cx", Kind: "codex", Health: driver.Ready, Driver: cd, Capabilities: caps},
		driver.Instance{ID: "pi", Kind: "pi", Health: driver.Ready, Driver: target, Capabilities: caps},
	)
	require.NoError(t, err)
	return daemon.Config{Token: "secret", Cwd: root, StateDir: root + "/state", AgentDir: agent, Pi: bin, Backends: reg, NoPlanUsage: true}
}

func transferPrompts(t *testing.T, files []string) []string {
	t.Helper()
	var prompts []string
	for _, path := range files {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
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
	}
	return prompts
}

func checkTransferLogs(t *testing.T, cfg daemon.Config, password string, extra ...string) {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(cfg.StateDir, "sessions", "index.sqlite*"))
	require.NoError(t, err)
	require.That(t, len(logs) != 0, "missing index")
	logs = append(logs, extra...)
	for _, path := range append(logs, filepath.Join(cfg.Cwd, "cx", "fixture-counts.jsonl")) {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Thatf(t, !bytes.Contains(raw, []byte(password)), "credential in %s", filepath.Base(path))
	}
}

// The legacy writer reserves Pi under the source logical ID and verifies its injected prefix.
func TestCodexToPiTransferWire(t *testing.T) {
	for _, mode := range []string{"reserved_queue", "readback", "handled", "unsafe_history"} {
		t.Run(mode, func(t *testing.T) {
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
			p := new(delayedPiRead)
			p.unavailable.Store(mode == "readback")
			cfg := codexPiTransferConfig(t, p)
			root, state, agent := cfg.Cwd, cfg.StateDir, cfg.AgentDir
			f, stop := legacyRecoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			other := recoveryPeer(t, f)
			list := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": root})
			cr := routeIDFor(list, "cx", "codex-fixture")
			pr := routeIDFor(list, "pi", "fixture-model")
			require.That(t, cr != "" && pr != "", "routes missing", list)
			open := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": "cx-source", "routeId": cr, "cwd": root})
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
			op := callResult[proto.OperationStatus](w, "session.submit", req("source", cr, history, "next", a.Meta.SelectionVersion))
			require.That(t, op.State == "accepted" || op.State == "completed", op)
			poll := func(id string) {
				w.waitCompleted(t, &op, id, 5*time.Second, id+" settled")
			}
			syncBoth := func(id string, count int) bool {
				for i, peer := range []*wire{w, other} {
					peer.call("operations.get", map[string]string{"operationId": id}, &op)
					require.That(t, !strings.Contains(stringify(peer.events), "Historical reference only;"), "unverified prefix in patch")
					follow(t, peer, []*proto.Snapshot{&a, &b}[i])
				}
				return a.Meta.MessageCount == count && b.Meta.MessageCount == count && reflect.DeepEqual(a.Items, b.Items)
			}
			poll("source")
			if mode == "reserved_queue" {
				// The operation can settle before the verified Codex history reaches either subscriber.
				waitFor(t, 5*time.Second, "both subscribers receive verified source history", func() bool {
					return syncBoth("source", 2)
				})
			}
			sel := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "routeId": pr, "expectedSelectionVersion": a.Meta.SelectionVersion})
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
				require.That(t, op.State == "queued", op)
				other.fails(proto.CodeUnavailable, "session.submit", req("steer", pr, "not sent", "steer", v))
				require.That(t, syncBoth("source", 2), "subscriber divergence before switch")
				require.That(t, !strings.Contains(stringify(a.Items), first), "unverified input visible before ACK")
				require.NoError(t, os.WriteFile(filepath.Join(root, "pi-release-ack"), nil, 0600))
			}
			w.mustWait(id, &op)
			idx, e := catalog.Open(state)
			require.NoError(t, e)
			defer idx.Close()
			if mode == "unsafe_history" {
				ts, e := idx.Transfers(t.Context(), lid)
				require.NoError(t, e)
				require.That(t, op.State == "failed" && op.Reason == "handoff_credential_material" && len(ts) == 0, "export rejection not preserved", op)
				return
			}
			if mode == "handled" {
				require.That(t, op.State == "completed", op)
				w.call("session.submit", request, &op)
				gs, e := idx.Segments(t.Context(), lid)
				require.NoError(t, e)
				ts, e := idx.Transfers(t.Context(), lid)
				require.NoError(t, e)
				require.That(t, len(gs) == 1 && len(ts) == 1 && ts[0].State == "handled" && ts[0].MessageID == "" && ts[0].TargetSegment == "", "handled credited a turn")
				w.call("session.submit", req("real-next", pr, "real input", "next", v), &op)
				require.That(t, op.State == "accepted", op)
				poll("real-next")
				ts, e = idx.Transfers(t.Context(), lid)
				require.NoError(t, e)
				require.That(t, len(ts) == 2 && ts[0].Target == ts[1].Target && ts[1].State == "verified", "next failed to switch on original binding")
				require.That(t, countTransferPrompt(t, root, first) == 1 && !strings.Contains(stringify(w.snapshot(h).Items), first),
					"handled input repeated or invented a user record")
				return
			}
			require.That(t, op.State == "accepted", op)
			if mode == "reserved_queue" {
				waitFor(t, 5*time.Second, "both subscribers receive the in-progress Pi delta", func() bool {
					for i, peer := range []*wire{w, other} {
						peer.call("operations.get", map[string]string{"operationId": "switch"}, &op)
						require.That(t, op.State == "accepted" && !strings.Contains(stringify(peer.events), "Historical reference only;"), "unsafe or prematurely settled live display")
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
				require.NoError(t, os.WriteFile(filepath.Join(root, "pi-release-turn"), nil, 0600))
			}
			poll("switch")
			if mode == "readback" {
				ts, e := idx.Transfers(t.Context(), lid)
				require.NoError(t, e)
				require.That(t, len(ts) == 1 && ts[0].State == "accepted" && ts[0].Receipt != "" && ts[0].MessageID != "" &&
					p.failures.Load() != 0, "missing durable exact evidence")
				snap := w.snapshot(h)
				require.That(t, !strings.Contains(stringify(snap.Items), "Historical reference only;") &&
					!strings.Contains(stringify(snap.Items), first), "unverified user visible")
				stop()
				p.unavailable.Store(false)
				f, _ = legacyRecoveryDaemon(t, cfg)
				w = recoveryPeer(t, f)
				w.call("session.open", map[string]string{"logicalId": lid}, &open)
				ts, e = idx.Transfers(t.Context(), lid)
				require.NoError(t, e)
				require.That(t, ts[0].State == "verified" && strings.Contains(stringify(w.snapshot(open.Session.Session).Items), first),
					"persisted Pi ACK and item not verified on restart")
				require.That(t, countTransferPrompt(t, root, first) == 1, "read-only recovery resent prompt")
				return
			}
			poll("next")
			waitFor(t, 5*time.Second, "two consistent subscribers", func() bool {
				return syncBoth("next", 6)
			})
			gs, e := idx.Segments(t.Context(), lid)
			require.NoError(t, e)
			require.That(t, len(gs) == 2 && gs[0].SeqEnd == 2 && gs[1].Key.Kind == "pi" && gs[1].SeqEnd == 6, "segment progress", gs)
			files, e := filepath.Glob(filepath.Join(agent, "sessions", "*", "*.jsonl"))
			require.NoError(t, e)
			require.That(t, len(files) == 1, files)
			prompts := transferPrompts(t, files)
			safeHistory, e := json.Marshal(strings.Replace(history, "demo123", "[redacted]", 1))
			require.NoError(t, e)
			require.That(t, len(prompts) == 2 && !(strings.Contains(prompts[0], "demo123")) && strings.Contains(prompts[0], string(safeHistory)) && strings.HasSuffix(prompts[0], first) && prompts[1] == "queued message", "actual target input did not match safe history and queue")
			checkTransferLogs(t, cfg, "demo123")
		})
	}
}

// The legacy writer replaces a deferred Pi target after rejection or local handling.
func TestDeferredPiNegativeThenFreshTransfer(t *testing.T) {
	for _, mode := range []string{"rejected", "handled"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_DEFER_PI_HEADER", "1")
			cfg := codexPiTransferConfig(t, nil)
			root, state, agent := cfg.Cwd, cfg.StateDir, cfg.AgentDir
			f, _ := legacyRecoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			pv := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": root})
			cr := routeIDFor(pv, "cx", "codex-fixture")
			pr := routeIDFor(pv, "pi", "fixture-model")
			opened := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": "cx-source", "routeId": cr, "cwd": root})
			h := opened.Session.Session
			v := w.snapshot(h).Meta.SelectionVersion
			var op proto.OperationStatus
			send := func(id, route, body string) {
				w.call("session.submit", map[string]any{"session": h, "operationId": id, "routeId": route, "text": body, "intent": "next", "expectedSelectionVersion": v}, &op)
			}
			poll := func(id string) {
				w.waitCompleted(t, &op, id, 5*time.Second, id)
			}
			const pw = "fixturePW42"
			const source = "curl -u alice:" + pw + " -ualice:" + pw + " --user alice:" + pw + " --user=alice:" + pw + " https://alice:" + pw + "@example.test/path\nshow -u plain someone@example.test"
			send("source", cr, source)
			poll("source")
			sel := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "routeId": pr, "expectedSelectionVersion": v})
			v = sel.SelectionVersion
			negative := "/fixture-" + mode
			send("negative", pr, negative)
			send("negative", pr, negative)
			want := "completed"
			if mode == "rejected" {
				want = "failed"
			}
			require.That(t, op.State == want, op)
			send("real", pr, "fresh input")
			require.That(t, op.State == "accepted", op)
			poll("real")
			send("real", pr, "fresh input")
			idx, e := catalog.Open(state)
			require.NoError(t, e)
			defer idx.Close()
			ts, e := idx.Transfers(t.Context(), opened.Session.LogicalID)
			require.NoError(t, e)
			require.That(t, len(ts) == 2 && ts[0].Target != ts[1].Target && ts[1].State == "verified", "candidate not retired")
			files, e := filepath.Glob(filepath.Join(agent, "sessions", "*", "*.jsonl"))
			require.NoError(t, e)
			prompts := transferPrompts(t, files)
			for _, body := range prompts {
				require.That(t, !strings.Contains(body, pw) && strings.Contains(body, "show -u plain someone@example.test") &&
					strings.Count(body, "[redacted]") == 4 && strings.Contains(body, "https://example.test/path") &&
					strings.HasSuffix(body, "fresh input"), "unsafe or incomplete actual target prompt")
			}
			neg, e := filepath.Glob(filepath.Join(agent, "sessions", "*", "*.negative"))
			require.NoError(t, e)
			require.That(t, len(prompts) == 1 && len(neg) == 1, "duplicate or missing prompt", len(prompts), len(neg))
			b, e := os.ReadFile(neg[0])
			require.NoError(t, e)
			require.That(t, bytes.Count(b, []byte("\n")) == 1, "resent negative input")
			checkTransferLogs(t, cfg, pw, neg[0])
		})
	}
}
