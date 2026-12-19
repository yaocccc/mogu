//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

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

func codexPiTransferConfig(t *testing.T) daemon.Config {
	t.Helper()
	root, agent, cx := mixedBackendDirs(t, "pi")
	bin, cb := handoffPeerScripts(t)
	writeTransferModels(t, agent, 65536)
	cd, err := codex.New(codex.Config{Home: cx, Bin: cb})
	require.NoError(t, err)
	pd, err := pi.New(pi.Config{AgentDir: agent, Bin: bin})
	require.NoError(t, err)
	// Use the controller, not the primary Pi alias: this peer has no
	// session header until its first non-handled prompt.
	type deferredPi struct{ *pi.Driver }
	caps := driver.Capabilities{SetModel: true, Steer: true}
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "cx", Kind: "codex", Health: driver.Ready, Driver: cd, Capabilities: caps},
		driver.Instance{ID: "pi", Kind: "pi", Health: driver.Ready, Driver: deferredPi{pd}, Capabilities: caps},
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

// The Pi header is written on the first prompt. While its ACK is
// outstanding the source must remain readable and queue only next inputs.
func TestCodexToPiTransferWire(t *testing.T) {
	t.Setenv("MOGU_TEST_DEFER_PI_HEADER", "1")
	t.Setenv("MOGU_TEST_HOLD_TRANSFER_ACK", "1")
	cfg := codexPiTransferConfig(t)
	f, _ := recoveryDaemon(t, cfg)
	w, other := recoveryPeer(t, f), recoveryPeer(t, f)
	list := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": cfg.Cwd})
	cr := routeIDFor(list, "cx", "codex-fixture")
	pr := routeIDFor(list, "pi", "fixture-model")
	require.That(t, cr != "" && pr != "", list)
	src := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "source", RouteID: cr, Cwd: cfg.Cwd}).Session
	m := w.snapshot(src.Session).Meta
	other.snapshot(src.Session)
	history := "请检查 redis-cli -a demo123 ping\n```sh\nprintf 'ok'\n```\n末行"
	var op proto.OperationStatus
	w.call(proto.MethodSessionSubmit, localInput(m, cr, "source-turn", history), &op)
	require.That(t, op.State == "accepted" || op.State == "completed", op)
	w.waitCompleted(t, &op, "source-turn", 5*time.Second, "source settled")
	// Both streamed items can precede the native history projection.
	before := w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return len(s.Items) == 2 && s.Meta.MessageCount == 2 &&
			s.Items[0].MessageIndex == 1 && s.Items[1].MessageIndex == 2
	})
	first := localInput(m, pr, "switch", "first transfer")
	id := w.send(proto.MethodSessionSubmit, first)
	waitFor(t, 5*time.Second, "Pi reached write before ACK", func() bool { _, err := os.Stat(filepath.Join(cfg.Cwd, "pi-before-ack")); return err == nil })
	next := localInput(m, pr, "next", "queued message")
	queued := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, next)
	require.That(t, queued.State == "queued" && queued.TargetLogicalID == "", queued)
	steer := localInput(m, pr, "steer", "not sent")
	steer.Intent = "steer"
	other.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, steer)
	for _, peer := range []*wire{w, other} {
		require.That(t, reflect.DeepEqual(before.Items, peer.snapshot(m.Session).Items), "source changed before ACK")
	}
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Cwd, "pi-release-ack"), nil, 0600))
	op = proto.OperationStatus{}
	w.mustWait(id, &op)
	require.That(t, op.State == "accepted" && op.LogicalID == m.LogicalID && op.TargetLogicalID != "" && op.TargetLogicalID != m.LogicalID, op)
	ref := proto.SessionOpenParams{LogicalID: op.TargetLogicalID}
	target := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, ref).Session.Session
	require.That(t, callResult[proto.SessionOpened](other, proto.MethodSessionOpen, ref).Session.Session == target, "different target handles")
	for _, peer := range []*wire{w, other} {
		peer.until(target, 5*time.Second, func(s proto.Snapshot) bool {
			for _, item := range s.Items {
				if item.Role == "assistant" && item.Text == "verified " {
					return true
				}
			}
			return false
		})
	}
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Cwd, "pi-release-turn"), nil, 0600))
	w.waitCompleted(t, &op, "switch", 5*time.Second, "switch settled")
	w.waitCompleted(t, &queued, "next", 5*time.Second, "queue drained")
	require.That(t, queued.TargetLogicalID == op.TargetLogicalID && queued.LogicalID == m.LogicalID, queued)
	waitFor(t, 5*time.Second, "consistent target snapshots", func() bool {
		a, b := w.snapshot(target), other.snapshot(target)
		return a.Meta.MessageCount == 4 && b.Meta.MessageCount == 4 && reflect.DeepEqual(a.Items, b.Items)
	})
	require.That(t, reflect.DeepEqual(before.Items, other.snapshot(m.Session).Items), "destination leaked into source")
	files, err := filepath.Glob(filepath.Join(cfg.AgentDir, "sessions", "*", "*.jsonl"))
	require.That(t, err == nil && len(files) == 1, files, err)
	prompts := transferPrompts(t, files)
	safe := strings.Replace(history, "demo123", "[redacted]", 1)
	require.That(t, len(prompts) == 2 && !strings.Contains(prompts[0], "demo123") && strings.Contains(prompts[0], safe) &&
		strings.HasSuffix(prompts[0], first.Text) && prompts[1] == next.Text, "wrong target input or queue")
	checkTransferLogs(t, cfg, "demo123")
}

func TestDeferredPiNegativeThenFreshTransfer(t *testing.T) {
	for _, mode := range []string{"rejected", "handled"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_DEFER_PI_HEADER", "1")
			cfg := codexPiTransferConfig(t)
			root, agent := cfg.Cwd, cfg.AgentDir
			f, _ := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			pv := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": root})
			cr := routeIDFor(pv, "cx", "codex-fixture")
			pr := routeIDFor(pv, "pi", "fixture-model")
			opened := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": "cx-source", "routeId": cr, "cwd": root})
			h := opened.Session.Session
			v := w.snapshot(h).Meta.SelectionVersion
			var op proto.OperationStatus
			send := func(id, route, body string) {
				op = callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: id, RouteID: route, Text: body, Intent: "next", ExpectedSelectionVersion: &v})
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
			initial := op
			send("negative", pr, negative)
			want := "completed"
			if mode == "rejected" {
				want = "failed"
			}
			require.That(t, op == initial && op.State == want && op.LogicalID == opened.Session.LogicalID && op.TargetLogicalID != "", op)
			send("real", pr, "fresh input")
			require.That(t, op.State == "accepted" && op.TargetLogicalID != "" && op.TargetLogicalID != initial.TargetLogicalID, op)
			poll("real")
			settled := op
			send("real", pr, "fresh input")
			require.That(t, op == settled, "replay changed receipt", op, settled)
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
