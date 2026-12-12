//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The native peer withholds assistant/tool deltas from thread/read until the
// client answers its second request. A terminal-only implementation cannot pass.
func TestMultiBackendCodexStreamWire(t *testing.T) {
	for _, mode := range []string{"single", "mixed", "unverified"} {
		t.Run(mode, func(t *testing.T) {
			mixed, unverified := mode != "single", mode == "unverified"
			root, e := os.MkdirTemp("/tmp", "mogu-e2e.")
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() { os.RemoveAll(root) })
			home, cx, cwd := filepath.Join(root, "home"), filepath.Join(root, "cx"), filepath.Join(root, "work")
			for _, p := range []string{home, cx, cwd} {
				if e = os.Mkdir(p, 0700); e != nil {
					t.Fatal(e)
				}
			}
			t.Setenv("HOME", home)
			t.Setenv("CODEX_HOME", cx)
			bin, e := filepath.Abs("../../tests/fake_codex_app_server.py")
			if e != nil {
				t.Fatal(e)
			}
			d, e := codex.New(codex.Config{Bin: bin, Home: cx})
			if e != nil {
				t.Fatal(e)
			}
			writeJSON(t, filepath.Join(cx, "fixture.json"), map[string]any{"requests": []string{"input", "command"}, "streamWhilePending": true, "mismatchedStreamInput": unverified})
			src := &captureRouteFake{drivertest.New(drivertest.Config{Namespace: "source", PublicHistory: []string{"source question", "source answer"}, ContextBytes: 65536, Models: []driver.Model{{Provider: "p", ID: "A"}}}), make(chan driver.Binding, 2)}
			instances := []driver.Instance{{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready, Capabilities: driver.Capabilities{Images: true, Approval: true, SetModel: true}}}
			if mixed {
				instances = append(instances, driver.Instance{ID: "source", Kind: "fake", Driver: src, Health: driver.Ready})
			}
			reg, e := driver.NewRegistry(instances...)
			if e != nil {
				t.Fatal(e)
			}
			cfg := daemon.Config{Token: "secret", StateDir: filepath.Join(root, "state"), Cwd: cwd, AgentDir: filepath.Join(home, "agent"), Backends: reg, NoPlanUsage: true}
			f, stop := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			var preview proto.ModelsPreviewResult
			w.call("models.preview", map[string]string{"cwd": cwd}, &preview)
			var route, from string
			for _, r := range preview.Routes {
				if r.BackendID == "source" {
					from = r.RouteID
				}
				if r.BackendID == "cx" && r.Model == "codex-fixture" {
					route = r.RouteID
				}
			}
			if route == "" || mixed && from == "" {
				t.Fatal(preview)
			}
			first := route
			if mixed {
				first = from
			}
			var o proto.SessionOpened
			w.call("session.new", map[string]string{"cwd": cwd, "creationId": "create", "routeId": first}, &o)
			h := o.Session.Session
			snap := w.snapshot(h)
			id := snap.Meta.LogicalID
			version := snap.Meta.SelectionVersion
			var op proto.OperationStatus
			if mixed {
				w.call("session.submit", proto.SubmitParams{Session: h, OperationID: "one", Text: "source question", RouteID: from, ExpectedSelectionVersion: &version, Intent: "next"}, &op)
				b := <-src.opened
				if e = src.AppendAssistant(b.Source().Key, op.NativeReceipt, "a1", "source answer"); e != nil {
					t.Fatal(e)
				}
				if e = src.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); e != nil {
					t.Fatal(e)
				}
				waitFor(t, 5*time.Second, "source done", func() bool {
					w.call("operations.get", proto.OperationRef{OperationID: "one"}, &op)
					return op.State == "completed"
				})
				var p proto.SelectionResult
				w.call("session.selectRoute", map[string]any{"session": h, "routeId": route, "expectedSelectionVersion": version}, &p)
				version = p.SelectionVersion
			}
			input := proto.SubmitParams{Session: h, OperationID: "cx-turn", Text: "on cx", RouteID: route, ExpectedSelectionVersion: &version, Intent: "next"}
			if !mixed {
				input.Images = []view.Image{{Data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aS5sAAAAASUVORK5CYII=", MimeType: "image/png"}}
			}
			w.call("session.submit", input, &op)
			if op.State != "accepted" {
				t.Fatal(op)
			}
			has := func(role, body string) bool {
				return slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == role && i.Text == body })
			}
			tick := func() {
				w.call("operations.get", proto.OperationRef{OperationID: "cx-turn"}, &op)
				for _, ev := range w.events {
					if strings.Contains(string(ev.Data), "UNATTRIBUTED_STREAM_SENTINEL") || strings.Contains(string(ev.Data), "Historical reference only;") || strings.Contains(string(ev.Data), "PRIVATE_REASONING_SENTINEL") {
						t.Fatal("unsafe native content on WS", ev.Event)
					}
					if unverified && (strings.Contains(string(ev.Data), "UNVERIFIED_INPUT_SENTINEL") || strings.Contains(string(ev.Data), "provisional answer") || strings.Contains(string(ev.Data), "progress output")) {
						t.Fatal("unverified segment leaked native presentation", ev.Event)
					}
				}
				follow(t, w, &snap)
			}
			waitFor(t, 6*time.Second, "first dialog and authenticated segment", func() bool {
				tick()
				return len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].Method == "input" && (has("user", "on cx") || unverified && has("history_gap", "handoff_unverified"))
			})
			reads := src.Counts().HistoryReads
			resp := func(v *string, confirm *bool) {
				q := snap.Meta.Dialogs[0]
				w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: v, Confirmed: confirm}, nil)
			}
			value := "continue"
			resp(&value, nil)
			if unverified {
				waitFor(t, 5*time.Second, "command with withheld projection", func() bool { tick(); return len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].Method == "confirm" })
				yes := true
				resp(nil, &yes)
				waitFor(t, 5*time.Second, "terminal not a readback proof", func() bool { tick(); return op.State == "completed" && has("history_gap", "handoff_unverified") })
				if snap.Meta.Model.ID != "" || snap.Meta.Stats.ContextTokens != nil {
					t.Fatal("unverified segment supplied model/usage")
				}
				return
			}
			waitFor(t, 6*time.Second, "typed patch before native terminal", func() bool {
				tick()
				return has("assistant", "provisional answer") && has("assistant", "ephemeral progress") && has("tool", "progress output") && snap.Meta.Stats.ContextTokens != nil && *snap.Meta.Stats.ContextTokens == 321 && snap.Meta.Stats.ContextWindow == 8192 && snap.Meta.Model.ID == "codex-fixture-mini" && len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].Method == "confirm"
			})
			if op.State != "accepted" || src.Counts().HistoryReads != reads {
				t.Fatal("stream required terminal or reread sealed source", op, reads, src.Counts())
			}
			checkContext := func(stats view.Stats) {
				t.Helper()
				if stats.ContextTokens == nil || *stats.ContextTokens != 321 || stats.ContextWindow != 8192 || stats.ContextPercent == nil || *stats.ContextPercent != 32100.0/8192 {
					t.Fatal("missing or inconsistent Codex context", stats)
				}
			}
			checkContext(snap.Meta.Stats)
			work := snap.Meta.Working
			if !work.Active || !work.Present || work.Turn != 1 || work.Started.IsZero() || work.Input != 298 || work.Output != 23 {
				t.Fatal("missing live native usage", work)
			}
			var userID string
			for _, it := range snap.Items {
				if it.Role == "user" && it.Text == input.Text {
					if userID != "" || !mixed && !reflect.DeepEqual(it.Images, input.Images) {
						t.Fatal("duplicate user message or lost live attachment")
					}
					userID = it.ID
				}
			}
			var liveID string
			for _, it := range snap.Items {
				if it.Role == "tool" && it.Text == "progress output" {
					liveID = it.ID
					if it.ToolName != "bash" || !it.Running || !strings.Contains(string(it.Arguments), "fixture action") || mixed && (it.Source != "cx" || it.SegmentID == "") {
						t.Fatal(it)
					}
				}
			}
			yes := true
			resp(nil, &yes)
			waitFor(t, 6*time.Second, "settled native rich projection", func() bool {
				tick()
				return op.State == "completed" && has("tool", "fixture output") && slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "thinking" && i.Thinking == "visible summary" }) && has("assistant", "fixture answer")
			})
			if has("assistant", "ephemeral progress") {
				t.Fatal("unpersisted progress became settled history")
			}
			if !slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.ID == liveID && i.HasResult && !i.Running }) {
				t.Fatal("native tool identity changed on settlement")
			}
			if !mixed && !slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "user" && reflect.DeepEqual(i.Images, input.Images) }) {
				t.Fatal("missing native attachment")
			}
			if !slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "user" && i.ID == userID && i.Text == input.Text }) {
				t.Fatal("user item changed identity")
			}
			if settled := snap.Meta.Working; settled.Active || !settled.Ended.After(work.Started) || settled.Output != work.Output {
				t.Fatal("missing settled metrics", settled)
			}
			checkContext(snap.Meta.Stats)
			final := snap.Items
			writers := func() [3]int {
				var n [3]int
				b, err := os.ReadFile(filepath.Join(cx, "fixture-counts.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				for i, action := range []string{"create", "thread/resume", "turn/start"} {
					n[i] = strings.Count(string(b), `"action": "`+action+`"`)
				}
				return n
			}
			before := writers()
			if before[0] != 1 || before[2] != 1 {
				t.Fatal("unexpected native writer counts", before)
			}
			if fresh := w.snapshot(h); stringify(final) != stringify(fresh.Items) {
				t.Fatalf("patch replay differs from fresh subscription: %s / %s", stringify(final), stringify(fresh.Items))
			}
			stop()
			f, _ = recoveryDaemon(t, cfg)
			w = recoveryPeer(t, f)
			w.call("session.open", map[string]string{"logicalId": id}, &o)
			cold := w.snapshot(o.Session.Session)
			checkContext(cold.Meta.Stats)
			if writers() != before {
				t.Fatal("cold open launched a writer or dispatched")
			}
			if stringify(cold.Items) != stringify(final) {
				t.Fatalf("cold items differ: %s / %s", stringify(cold.Items), stringify(final))
			}
		})
	}
}
