//go:build linux

package daemon_test

import (
	"encoding/json"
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
// copy as instructions. No catalog rows or handoff receipts are seeded.
func richJourneyConfig(t *testing.T, origin string) daemon.Config {
	t.Helper()
	cfg := edgeBackendConfig(t)
	root, agent, cx := cfg.Cwd, cfg.BackendConfigs[0].Root, cfg.BackendConfigs[1].Root
	const seedID = "e2e00000-0000-4000-8000-000000000001"
	if origin == "pi" {
		dir := filepath.Join(agent, "sessions", "project")
		require.NoError(t, os.MkdirAll(dir, 0700))
		body := fmt.Sprintf(`{"type":"session","version":3,"id":"%s","cwd":%q}
{"type":"message","id":"p1","parentId":null,"message":{"role":"user","content":[{"type":"text","text":"turn 01"},{"type":"image","mimeType":"image/png","data":"%s"}]}}
{"type":"message","id":"p2","parentId":"p1","message":{"role":"assistant","content":[{"type":"toolCall","id":"original","name":"bash","arguments":{"command":"seed only"}}],"stopReason":"toolUse"}}
{"type":"message","id":"p3","parentId":"p2","message":{"role":"toolResult","toolCallId":"original","toolName":"bash","content":[{"type":"text","text":"seed tool result"}]}}
{"type":"compaction","id":"p4","parentId":"p3","summary":"seed compacted","firstKeptEntryId":"p1","tokensBefore":8000}
{"type":"custom","id":"p5","parentId":"p4","customType":"example.metrics","data":{"version":1,"compactionId":"p4","estimated":true,"beforeTokens":8000,"afterTokens":1234}}
{"type":"message","id":"p6","parentId":"p5","message":{"role":"assistant","content":[{"type":"text","text":"native reply"}],"stopReason":"stop"}}
`, seedID, root, journeyPNG)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "original.jsonl"), []byte(body), 0600))
	} else {
		dir := filepath.Join(cx, "fixture-threads")
		require.NoError(t, os.Mkdir(dir, 0700))
		body := fmt.Sprintf(`{"id":"%s","sessionId":"%s","cliVersion":"0.153.2","preview":"","createdAt":1,"updatedAt":1,"cwd":%q,"source":"cli","status":{"type":"idle"},"ephemeral":false,"historyMode":"legacy","modelProvider":"openai","_archived":false,"_model":"codex-fixture","turns":[{"id":"seed-turn","status":"completed","itemsView":"full","items":[{"id":"u","type":"userMessage","content":[{"type":"text","text":"turn 01"},{"type":"image","url":"data:image/png;base64,%s"}]},{"id":"original","type":"commandExecution","command":"seed only","status":"completed","aggregatedOutput":"seed tool result"},{"id":"compact","type":"contextCompaction"},{"id":"a","type":"agentMessage","text":"native reply"}]}]}`, seedID, seedID, root, journeyPNG)
		require.NoError(t, os.WriteFile(filepath.Join(dir, seedID+".json"), []byte(body), 0600))
	}
	return cfg
}

func openJourney(t *testing.T, cfg daemon.Config) (edgeFixture, map[string]string, string, proto.SessionOpened) {
	t.Helper()
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root, stop: stop}
	pv := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: f.root})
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
	return e, routes, id, callResult[proto.SessionOpened](w, "session.open", proto.SessionOpenParams{LogicalID: id})
}

func journeySnapshot(w *wire, session string) proto.Snapshot {
	w.t.Helper()
	raw := callResult[json.RawMessage](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: session, MaxBytes: 64 << 10, ToolDisplay: true})
	var fields struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	require.NoError(w.t, json.Unmarshal(raw, &fields))
	for i, item := range fields.Items {
		require.That(w.t, item["segmentId"] == nil && item["historyGap"] == nil, "unexpected segmented history", i)
	}
	var s proto.Snapshot
	require.NoError(w.t, json.Unmarshal(raw, &s))
	return s
}

func journeyUsers(s proto.Snapshot) []string {
	var users []string
	for _, it := range s.Items {
		if it.Role == "user" {
			users = append(users, it.Text)
		}
	}
	return users
}

// Live rows already have ordinals. Wait for readback to replace the last
// Pi user ID with the fake_rpc entry cursor before saving the hot snapshot.
func journeyUserRecorded(items []view.Item, seeded bool) bool {
	for _, it := range slices.Backward(items) {
		if it.Role == "user" {
			entry := it.MessageIndex - 1
			if seeded {
				entry++ // p5 is an entry but not an indexed message
			}
			return it.ID == fmt.Sprintf("e%d/0", entry)
		}
	}
	return false
}

func journeyPersistedItems(t *testing.T, hot proto.Snapshot, seeded bool) []view.Item {
	t.Helper()
	want := slices.Clone(hot.Items)
	// The Pi seed has six entries but only five indexed messages (p5 is
	// metrics). The controller preserves fake_rpc entry IDs after settlement.
	entries, messages := 0, 0
	if seeded {
		entries, messages = 6, 5
	}
	seen, persisted := map[string]bool{}, map[string]bool{}
	turn, user := 0, 0
	for i, it := range want {
		require.That(t, it.ID != "" && !seen[it.ID], "missing or duplicate hot ID", i, it.ID)
		seen[it.ID] = true
		if hot.Meta.Source == "pi" && it.MessageIndex > messages && (it.Role == "user" || it.Role == "assistant") {
			n := it.MessageIndex - messages
			persistedID := fmt.Sprintf("e%d/0", entries+n-1)
			expected := persistedID
			if it.Role == "user" {
				turn++
				user = n
			} else {
				// The first turn uses bare live IDs. New turns have their
				// own namespace; tool messages also advance the block index.
				expected = fmt.Sprintf("live-%d/0", n-user+1)
				if turn > 1 {
					expected = fmt.Sprintf("pi:display:%d:%s", turn, expected)
				}
			}
			require.That(t, it.ID == expected, "unexpected Pi entry ID", i, it.ID, expected)
			want[i].ID = persistedID
		}
		id := want[i].ID
		require.That(t, !persisted[id], "duplicate persisted ID", i, id)
		persisted[id] = true
	}
	return want
}

// Compare each independent native projection before and after restart.
func TestMultiBackendRichJourneyTrace(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{"pi", "cx"} {
		t.Run(origin, func(t *testing.T) {
			t.Parallel()
			cfg := richJourneyConfig(t, origin)
			e, routes, id, o := openJourney(t, cfg)
			w := e.w
			h := o.Session.Session
			other := "pi"
			if origin == "pi" {
				other = "cx"
			}
			journeySnapshot(w, h)
			ids := []string{id}
			users := []string{"turn 01"}
			var hot []proto.Snapshot
			if origin == "pi" {
				users[0] += " [image1]"
			} // Pi numbers inline attachments in its display text.
			// Exercise all distinct journey transitions (seeded origin -> origin
			// turn -> handoff to other -> tool turn on other -> follow-up on other
			// -> handoff back to origin -> follow-up on origin). Run the full 17-turn
			// soak when MOGU_STRESS=1.
			totalTurns, handoffOut, toolAt, handoffBack := 7, 3, 4, 6
			if os.Getenv("MOGU_STRESS") == "1" {
				totalTurns, handoffOut, toolAt, handoffBack = 18, 11, 12, 16
			}
			for n := 2; n <= totalTurns; n++ {
				dest := origin
				if n >= handoffOut && n < handoffBack {
					dest = other
				}
				text := fmt.Sprintf("turn %02d", n)
				body := text
				if n == handoffOut || n == handoffBack {
					draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
						Session: h, TargetBackend: dest,
					})
					opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
						CreationID: fmt.Sprintf("rich-handoff-%d", n), RouteID: routes[dest], Cwd: draft.Cwd,
					}).Session
					require.That(t, !slices.Contains(ids, opened.LogicalID), opened)
					ids = append(ids, opened.LogicalID)
					h = opened.Session
					journeySnapshot(w, h)
					users = nil
					body = draft.Text + text
				}
				toolTurn := n == toolAt
				if toolTurn {
					if dest == "pi" {
						text = "/mogu-big"
						body = text
					} else {
						writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
					}
				}
				op := fmt.Sprintf("rich-%d", n)
				e.submit(h, routes[dest], op, body, "accepted")
				if toolTurn && dest == "cx" {
					edgeAnswer(w, h, w.singleRouteDialog(h, 3*time.Second))
				}
				status := e.await(t, op, "completed")
				require.That(t, status.LogicalID == ids[len(ids)-1], status)
				users = append(users, text)
				if toolTurn && dest == "cx" {
					writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
				}
				// Wait for indexed native rows, not just a terminal or a streaming delta.
				var last proto.Snapshot
				waitFor(t, 4*time.Second, "indexed native rows", func() bool {
					last = journeySnapshot(w, h)
					if last.Meta.Busy || len(last.Items) < 2 || last.Items[len(last.Items)-1].Role != "assistant" {
						return false
					}
					got := journeyUsers(last)
					if len(got) != len(users) {
						return false
					}
					if dest == "pi" && !journeyUserRecorded(last.Items, len(ids) == 1) {
						return false
					}
					if len(ids) > 1 {
						if !strings.HasPrefix(got[0], "# Conversation Handoff") || !strings.HasSuffix(got[0], users[0]) {
							return false
						}
						got[0] = users[0]
					}
					return slices.Equal(got, users) && last.Items[len(last.Items)-1].MessageIndex > 0
				})
				// A Pi draft publishes its owner on the first confirmed native
				// projection, not necessarily when the operation completes.
				require.That(t, last.Meta.LogicalID == ids[len(ids)-1] && last.Meta.Source == dest, last.Meta)
				if n == handoffOut-1 || n == handoffBack-1 || n == totalTurns {
					require.That(t, last.Items[len(last.Items)-2].MessageIndex > 0, last.Meta)
					hot = append(hot, last)
				}
			}
			tools := map[string]view.Item{}
			var compact bool
			for i, snap := range hot {
				for _, it := range snap.Items {
					if it.Role == "tool" && it.ToolName == "bash" {
						_, duplicate := tools[snap.Meta.Source]
						require.That(t, !duplicate, "duplicate tool projection", snap.Meta.Source)
						tools[snap.Meta.Source] = it
					}
					if i == 0 && (origin == "cx" && it.Role == "compaction" || origin == "pi" && it.Role == "system" && strings.HasSuffix(it.Text, "seed compacted") && it.Compaction == nil) {
						compact = true
					}
				}
				if i > 0 {
					first := snap.Items[0]
					require.That(t, strings.Contains(first.Text, "turn 01") && !strings.Contains(first.Text, "seed tool result") && !strings.Contains(first.Text, "seed only") && !strings.Contains(first.Text, journeyPNG) && len(first.Images) == 0, "unsafe handoff")
				}
			}
			require.That(t, len(hot) == 3 && compact && hot[0].Meta.NativeID != hot[2].Meta.NativeID, "incorrect native histories")
			require.That(t, slices.Equal(hot[0].Items[0].Images, []view.Image{{MimeType: "image/png", Data: journeyPNG}}) && !strings.Contains(stringify(hot), "Historical reference only;"), "image or wrapper regression")
			seed, next := tools[origin], tools[other]
			output, cmd := "fixture output", "fixture action"
			if other == "pi" {
				output, cmd = "BIG_LINE_300", "fixture-big-output"
			}
			require.That(t, seed.Text == "seed tool result" && strings.Contains(string(seed.Arguments), "seed only") && strings.Contains(next.Text, output) && strings.Contains(string(next.Arguments), cmd) && seed.ID != next.ID && seed.ToolID != next.ToolID, "same-name tools lost their distinct result, arguments or identity")
			counts := func() [4]int {
				_, inputs := e.piCalls(t)
				return [4]int{len(inputs), e.cxCount(t, "turn/start"), starts(t, e.root), e.cxCount(t, "thread/resume") + e.cxCount(t, "create")}
			}
			before := counts()
			otherTurns := handoffBack - handoffOut
			originTurns := (totalTurns - 1) - otherTurns
			wantPi := otherTurns
			if origin == "pi" {
				wantPi = originTurns
			}
			require.That(t, before[0] == wantPi && before[1] == (totalTurns-1)-wantPi && len(edgeFileSet(t, filepath.Join(cfg.BackendConfigs[0].Root, "sessions"))) == before[2] && len(edgeFileSet(t, filepath.Join(e.cxHome, "fixture-threads"))) == before[3] && before[2]+before[3] == 3, "extra writer/send", before)
			e.stop()
			f, _ := recoveryDaemon(t, cfg)
			w = recoveryPeer(t, f)
			for i, logicalID := range ids {
				w.call("session.open", proto.SessionOpenParams{LogicalID: logicalID}, &o)
				cold := journeySnapshot(w, o.Session.Session)
				require.That(t, counts() == before, "cold reopen acquired a writer", i)
				want := journeyPersistedItems(t, hot[i], i == 0)
				require.That(t, stringify(cold.Items) == stringify(want), "cold reopen differs", i)
			}
		})
	}
}
