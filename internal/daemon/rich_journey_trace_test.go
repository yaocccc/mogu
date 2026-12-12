//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

const journeyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aS5sAAAAASUVORK5CYII="

// One pre-existing native user turn, with rich records the handoff must NOT
// copy as instructions. No catalog rows, segments or handoff receipts are seeded.
func richJourneyConfig(t *testing.T, origin string) daemon.Config {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "mogu-e2e.")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	agent, cx, home := filepath.Join(root, "agent"), filepath.Join(root, "cx"), filepath.Join(root, "home")
	for _, dir := range []string{agent, cx, home} {
		if err = os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", cx)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t.Setenv("MOGU_TEST_DIR", root)
	bin, err := filepath.Abs("testdata/queue_edge_peer.py")
	require.NoError(t, err)
	writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": 200000}}}}})
	const seedID = "e2e00000-0000-4000-8000-000000000001"
	if origin == "pi" {
		dir := filepath.Join(agent, "sessions", "project")
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"type":"session","version":3,"id":"%s","cwd":%q}
{"type":"message","id":"p1","parentId":null,"message":{"role":"user","content":[{"type":"text","text":"turn 01"},{"type":"image","mimeType":"image/png","data":"%s"}]}}
{"type":"message","id":"p2","parentId":"p1","message":{"role":"assistant","content":[{"type":"toolCall","id":"original","name":"bash","arguments":{"command":"seed only"}}],"stopReason":"toolUse"}}
{"type":"message","id":"p3","parentId":"p2","message":{"role":"toolResult","toolCallId":"original","toolName":"bash","content":[{"type":"text","text":"seed tool result"}]}}
{"type":"compaction","id":"p4","parentId":"p3","summary":"seed compacted","firstKeptEntryId":"p1","tokensBefore":8000}
{"type":"custom","id":"p5","parentId":"p4","customType":"sol-pi-online-context-metrics-v1","data":{"version":1,"compactionId":"p4","estimated":true,"beforeTokens":8000,"afterTokens":1234}}
{"type":"message","id":"p6","parentId":"p5","message":{"role":"assistant","content":[{"type":"text","text":"native reply"}],"stopReason":"stop"}}
`, seedID, root, journeyPNG)
		if err = os.WriteFile(filepath.Join(dir, "original.jsonl"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		dir := filepath.Join(cx, "fixture-threads")
		if err = os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"id":"%s","sessionId":"%s","cliVersion":"0.153.2","preview":"","createdAt":1,"updatedAt":1,"cwd":%q,"source":"cli","status":{"type":"idle"},"ephemeral":false,"historyMode":"legacy","modelProvider":"openai","_archived":false,"_model":"codex-fixture","turns":[{"id":"seed-turn","status":"completed","itemsView":"full","items":[{"id":"u","type":"userMessage","content":[{"type":"text","text":"turn 01"},{"type":"image","url":"data:image/png;base64,%s"}]},{"id":"original","type":"commandExecution","command":"seed only","status":"completed","aggregatedOutput":"seed tool result"},{"id":"compact","type":"contextCompaction"},{"id":"a","type":"agentMessage","text":"native reply"}]}]}`, seedID, seedID, root, journeyPNG)
		if err = os.WriteFile(filepath.Join(dir, seedID+".json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return daemon.Config{Token: "secret", Cwd: root, AgentDir: agent, StateDir: filepath.Join(root, "state"), DefaultBackend: "pi", NoPlanUsage: true, BackendConfigs: []daemon.BackendConfig{{ID: "pi", Driver: "pi", Enabled: true, Bin: bin, Root: agent}, {ID: "cx", Driver: "codex", Enabled: true, Bin: bin, Root: cx}}}
}

func TestMultiBackendRichJourneyTrace(t *testing.T) {
	for _, origin := range []string{"pi", "cx"} {
		t.Run(origin, func(t *testing.T) {
			cfg := richJourneyConfig(t, origin)
			f, stop := legacyRecoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			e := edgeFixture{fixture: f, w: w, cxHome: os.Getenv("CODEX_HOME")}
			var pv proto.ModelsPreviewResult
			w.call("models.preview", proto.ModelsPreviewParams{Cwd: f.root}, &pv)
			routes := map[string]string{}
			for _, r := range pv.Routes {
				if r.Model == "fixture-model" || r.Model == "codex-fixture" {
					routes[r.BackendID] = r.RouteID
				}
			}
			var list proto.SessionsListResult
			waitFor(t, 5*time.Second, "imported native session", func() bool {
				w.call("sessions.list", proto.SessionsListParams{}, &list)
				return len(list.Sessions) == 1
			})
			id := list.Sessions[0].LogicalID
			var o proto.SessionOpened
			w.call("session.open", proto.SessionOpenParams{LogicalID: id}, &o)
			h := o.Session.Session
			other := "pi"
			if origin == "pi" {
				other = "cx"
			}
			v := e.pick(h, routes[origin], w.snapshot(h).Meta.SelectionVersion)
			users, sources := []string{"turn 01"}, []string{origin}
			if origin == "pi" {
				users[0] += " [image1]"
			} // Pi numbers inline attachments in its display text.
			for n := 2; n <= 18; n++ {
				dest := origin
				if n >= 11 && n <= 15 {
					dest = other
				}
				if n == 11 || n == 16 {
					v = e.pick(h, routes[dest], v)
				}
				text := fmt.Sprintf("turn %02d", n)
				toolTurn := n == 12
				if toolTurn {
					if dest == "pi" {
						text = "/mogu-big"
					} else {
						writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
					}
				}
				users = append(users, text)
				sources = append(sources, dest)
				op := fmt.Sprintf("rich-%d", n)
				e.submit(h, routes[dest], op, text, v, "accepted")
				if toolTurn && dest == "cx" {
					q := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
					edgeAnswer(w, h, q.Meta.Dialogs[0])
				}
				e.await(t, op, "completed")
				if toolTurn && dest == "cx" {
					writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
				}
				// A terminal receipt is not a published, readable history checkpoint.
				// Each turn in this journey must independently become visible before the next submit.
				w.until(h, 4*time.Second, func(s proto.Snapshot) bool {
					if s.Meta.Busy || len(s.Items) == 0 || s.Items[len(s.Items)-1].Role != "assistant" {
						return false
					}
					var visible []string
					for _, it := range s.Items {
						if it.HistoryGap != "" {
							return false
						}
						if it.Role == "user" {
							visible = append(visible, it.Text)
						}
					}
					return slices.Equal(visible, users)
				})
			}
			// Codex may have published the last text as a streaming delta.
			// Wait for native readback (including its message index) before
			// comparing every field with the post-restart projection.
			hot := w.until(h, 4*time.Second, func(s proto.Snapshot) bool {
				n := len(s.Items)
				return n > 1 && s.Items[n-2].Text == "turn 18" && s.Items[n-2].MessageIndex > 0 && s.Items[n-1].MessageIndex > 0
			})
			var got, src, segments []string
			tools := map[string]view.Item{}
			var compact bool
			for _, it := range hot.Items {
				if len(segments) == 0 || segments[len(segments)-1] != it.SegmentID {
					segments = append(segments, it.SegmentID)
				}
				if it.Role == "user" {
					got = append(got, it.Text)
					src = append(src, it.Source)
				}
				if it.Role == "tool" && it.ToolName == "bash" {
					if _, duplicate := tools[it.Source]; duplicate {
						t.Fatal("duplicate tool projection", it.Source)
					}
					tools[it.Source] = it
				}
				if it.Source == origin && (origin == "cx" && it.Role == "compaction" || origin == "pi" && it.Compaction != nil && it.Compaction.BeforeTokens == 8000 && it.Compaction.AfterTokens == 1234) {
					compact = true
				}
			}
			if !slices.Equal(users, got) || !slices.Equal(src, sources) || len(segments) != 3 || segments[0] == segments[2] || !compact {
				t.Fatal("incorrect rich segment order", src, segments, compact)
			}
			if !slices.Equal(hot.Items[0].Images, []view.Image{{MimeType: "image/png", Data: journeyPNG}}) || strings.Contains(stringify(hot.Items), "Historical reference only;") {
				t.Fatal("image or wrapper regression")
			}
			seed, next := tools[origin], tools[other]
			output, cmd := "fixture output", "fixture action"
			if other == "pi" {
				output, cmd = "BIG_LINE_300", "fixture-big-output"
			}
			if seed.Text != "seed tool result" || !strings.Contains(string(seed.Arguments), "seed only") || !strings.Contains(next.Text, output) || !strings.Contains(string(next.Arguments), cmd) || seed.ID == next.ID || seed.ToolID == next.ToolID {
				t.Fatal("same-name tools lost their distinct result, arguments or identity")
			}
			counts := func() [4]int {
				_, inputs := e.piCalls(t)
				return [4]int{len(inputs), e.cxCount(t, "turn/start"), starts(t, e.root), e.cxCount(t, "thread/resume") + e.cxCount(t, "create")}
			}
			before := counts()
			wantPi := 5
			if origin == "pi" {
				wantPi = 12
			}
			if before[0] != wantPi || before[1] != 17-wantPi || len(edgeFileSet(t, filepath.Join(cfg.AgentDir, "sessions"))) != 1 || len(edgeFileSet(t, filepath.Join(e.cxHome, "fixture-threads"))) != 1 {
				t.Fatal("extra writer/send", before)
			}
			stop()
			f, _ = legacyRecoveryDaemon(t, cfg)
			w = recoveryPeer(t, f)
			w.call("session.open", proto.SessionOpenParams{LogicalID: id}, &o)
			cold := w.snapshot(o.Session.Session)
			require.That(t, stringify(cold.Items) == stringify(hot.Items) && counts() == before, "cold reopen differs or acquired a writer")
		})
	}
}
