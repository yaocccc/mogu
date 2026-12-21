//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Each script owns its daemon, observer and native journal. The shared checks
// replay patches on the observer and inspect the writer's actual side effects.
func TestPiControllerScenarios(t *testing.T) {
	hold := []string{"/controller-hold"}
	for _, tc := range []struct {
		name    string
		run     func(*piScenarioRun)
		prompts []string
	}{
		{"NewSend", (*piScenarioRun).newSend, []string{"new session"}},
		{"Stream", (*piScenarioRun).stream, hold},
		{"Workers", (*piScenarioRun).workers, hold},
		{"Dialogs", (*piScenarioRun).dialogs, hold},
		{"Queues", (*piScenarioRun).queues, []string{"/controller-hold", "native interruption", "native follow-up"}},
		{"Abort", (*piScenarioRun).abort, hold},
		{"Compact", (*piScenarioRun).compact, []string{"to compact", "/controller-hold"}},
		{"Fork", (*piScenarioRun).forkTurn, []string{"fork this turn"}},
		{"Commands", (*piScenarioRun).commandsList, nil},
		{"Model", (*piScenarioRun).model, []string{"check model"}},
		{"Speed", (*piScenarioRun).speed, []string{"check speed"}},
		{"Reopen", (*piScenarioRun).reopen, []string{"before close", "after reopen"}},
		{"Idle", (*piScenarioRun).idle, []string{"leave this session idle"}},
		{"Failure", (*piScenarioRun).failure, hold},
		{"History", (*piScenarioRun).history, []string{strings.Repeat("a", 1500), strings.Repeat("b", 1500)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for index, name := range []string{"first", "secondary"} {
				t.Run(name, func(t *testing.T) {
					p := piScenarioFixture(t, tc.name, index)
					require.That(t, p.path == "controller" && p.owner.ID == p.cfg.BackendConfigs[index].ID, p.path, p.owner.ID)
					file, draft := p.writerFile(), p.view.Meta
					checkControllerDraft(p, index, file)

					tc.run(p)

					starts := 1
					if tc.name == "Reopen" {
						starts++
						if index == 0 {
							for _, ref := range []proto.SessionOpenParams{{File: file}, {LogicalID: draft.LogicalID}} {
								opened := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, ref).Session
								require.That(t, opened.Session == p.h && opened.NativeID == draft.NativeID && opened.File == file, opened)
							}
						}
					}
					require.That(t, len(p.journal("start")) == starts && p.writerFile() == file, "unexpected writer count or target")
					_, prompts := p.piCalls(t)
					require.That(t, slices.Equal(prompts, tc.prompts), "native inputs", prompts)
					rows := edgeRows(t, file)
					require.That(t, len(rows) > 0 && rows[0]["type"] == "session" && rows[0]["id"] == draft.NativeID &&
						rows[0]["cwd"] == p.root, "wrong native session header")
					if tc.name == "Commands" {
						require.That(t, len(rows) == 1, "command discovery wrote history")
						return
					}
					m := p.view.Meta
					require.That(t, m.Session == p.h && m.LogicalID == draft.LogicalID && m.NativeID == draft.NativeID &&
						m.Cwd == p.root && m.File == draft.File && m.NativeDelete == (index == 1) && m.Source == p.owner.ID &&
						m.SelectedRoute == p.pi && m.SelectionVersion == p.v && m.BindingEpoch > 0 && !m.Busy, m.SessionInfo)
					checkControllerReceipts(p, tc.name)
					checkControllerEvents(p, tc.name, draft)
					if tc.name == "Speed" {
						p.speedRoutes()
					}
				})
			}
		})
	}
}

func (p *piScenarioRun) speedRoutes() {
	t := p.t
	models := callResult[proto.ModelsResult](p.w, proto.MethodSessionModels, proto.SessionRef{Session: p.h})
	for _, id := range []string{p.pi, p.second} {
		require.That(t, slices.ContainsFunc(models.Routes, func(r proto.ModelRoute) bool {
			return r.RouteID == id && r.SharedSpeed && slices.Equal(r.Speeds, []string{"normal", "fast", "ultrafast"})
		}), models.Routes)
	}
	for _, v := range []proto.SpeedSetParams{{BackendID: p.owner.ID, Level: "warp"}, {Level: "fast"}, {BackendID: "absent", Level: "fast"}} {
		err := p.call(proto.MethodSpeedSet, v, nil)
		require.That(t, err != nil && (err.Code == proto.CodeBadRequest || err.Code == proto.CodeUnavailable), v, err)
	}
	for _, tc := range []struct{ intent, level string }{{"next", "warp"}, {"steer", "normal"}, {"followUp", "ultrafast"}} {
		v := proto.SubmitParams{Session: p.h, RouteID: p.pi, ExpectedSelectionVersion: &p.v, OperationID: "override",
			Text: "forbidden", Intent: tc.intent, Speed: tc.level}
		err := p.call(proto.MethodSessionSubmit, v, nil)
		require.That(t, err != nil && err.Code == proto.CodeBadRequest, tc, err)
	}
	// The observer changes the shared preference. Its own save callback
	// and the initiator's speed.changed must agree with the pushed view.
	changed := callResult[proto.SpeedState](p.observer, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: p.owner.ID, Level: "ultrafast"})
	require.That(t, changed.BackendID == p.owner.ID && changed.Level == "ultrafast", changed)
	p.check("live-change", func(s proto.Snapshot) bool { return s.Meta.Speed == "ultrafast" })
	var updates []proto.SpeedState
	for _, e := range p.w.events {
		if e.Event == proto.EventSpeedChanged {
			var state proto.SpeedState
			require.NoError(t, json.Unmarshal(e.Data, &state))
			updates = append(updates, state)
		}
	}
	require.That(t, len(updates) == 2 && updates[0].Level == "fast" && updates[0].BackendID == p.owner.ID &&
		updates[0].Revision < changed.Revision && updates[1] == changed, updates, changed)
	first := p.pi
	p.pi, p.v = p.second, p.pick(p.h, p.second, p.v)
	s := p.turnSpeed("override", "one turn", 3, "normal")
	require.That(t, s.Meta.Model.ID == "fixture-second" && s.Meta.Speed == "normal", s.Meta.Model, s.Meta.Speed)
	require.That(t, slices.Contains(callResult[[]proto.SpeedState](p.w, proto.MethodSpeedList, nil), changed))
	p.pi, p.v = first, p.pick(p.h, first, p.v)
	s = p.turnAt("inherit", "restore shared", 5)
	require.That(t, s.Meta.Model.ID == "fixture-model" && s.Meta.Speed == "ultrafast", s.Meta.Model, s.Meta.Speed)
	file := p.writerFile()
	p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
	s = p.check("speed-closed", func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
	require.That(t, s.Meta.Speed == "" && len(p.journal("start")) == 1, s.Meta.Speed)
	s = p.turnAt("reopened", "new writer", 7)
	require.That(t, s.Meta.Speed == "ultrafast" && len(p.journal("start")) == 2 && p.writerFile() == file, s.Meta.Speed)
	var speeds, writes []string
	for _, row := range p.journal("settings_at_prompt") {
		speeds = append(speeds, row["model"].(string)+":"+row["fast"].(string))
	}
	for _, row := range p.journal("speed_write") {
		writes = append(writes, row["method"].(string)+":"+row["level"].(string))
	}
	_, inputs := p.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"check speed", "one turn", "restore shared", "new writer"}), inputs)
	require.That(t, slices.Equal(speeds, []string{"fixture-model:fast", "fixture-second:normal", "fixture-model:ultrafast", "fixture-model:ultrafast"}), speeds)
	require.That(t, slices.Equal(writes, []string{"codex-fast.apply:normal", "codex-fast.set:fast", "codex-fast.set:ultrafast", "codex-fast.apply:normal", "codex-fast.apply:ultrafast", "codex-fast.apply:ultrafast"}), writes)
	data, err := os.ReadFile(filepath.Join(p.owner.Root, "codex-fast.json"))
	require.NoError(t, err)
	var saved struct{ Level string }
	require.NoError(t, json.Unmarshal(data, &saved))
	require.That(t, saved.Level == "ultrafast", saved)
	_, err = os.Stat(filepath.Join(p.root, "secondary", "codex-fast.json"))
	require.That(t, os.IsNotExist(err), err)
}

// Inspect the original response or pushed edge, not a later poll which might
// hide a missing transition, an incorrect ACK, or a full replacement patch.
func controllerNote[T any](p *piScenarioRun, key string) T {
	p.t.Helper()
	value, ok := p.out[key]
	require.That(p.t, ok, "missing observation", key)
	var result T
	require.NoError(p.t, json.Unmarshal([]byte(stringify(value)), &result))
	return result
}

func controllerReply[T any](p *piScenarioRun, method string) T {
	p.t.Helper()
	return controllerNote[struct{ Result T }](p, "reply:"+method).Result
}

func checkControllerDraft(p *piScenarioRun, index int, file string) {
	p.t.Helper()
	opened := controllerReply[proto.SessionOpened](p, proto.MethodSessionNew).Session
	draft := p.view.Meta
	alias := ""
	if index == 0 {
		alias = file
	}
	require.That(p.t, opened.Session == p.h && draft.Session == p.h && opened.NativeID != "" && opened.NativeID == draft.NativeID &&
		opened.File == alias && draft.File == alias && !opened.NativeDelete && !draft.NativeDelete && opened.Cwd == p.root &&
		opened.SelectedRoute == p.pi && opened.SelectionVersion == p.v && p.v > 0 &&
		opened.BindingEpoch == draft.BindingEpoch && draft.BindingEpoch > 0, opened, draft.SessionInfo)
}

func checkControllerAck(p *piScenarioRun, ack proto.OperationStatus, intent, state string) {
	p.t.Helper()
	require.That(p.t, ack.State == state && ack.Seq > 0 && ack.OperationID != "" && ack.Intent == intent &&
		ack.LogicalID == p.view.Meta.LogicalID && ack.TargetLogicalID == "" && ack.RouteID == p.pi &&
		ack.SelectionVersion == p.v && ack.Reason == "" && ack.NativeReceipt == "", ack)
}

func checkControllerEnd(p *piScenarioRun, ack, end proto.OperationStatus, state, reason string) {
	p.t.Helper()
	want := ack
	want.Seq, want.State, want.Reason = end.Seq, state, reason
	require.That(p.t, end.Seq > ack.Seq && end == want, ack, end)
}

func checkControllerReceipts(p *piScenarioRun, scenario string) {
	p.t.Helper()
	// Only these scripts deliver a second next turn. Steer/follow-up and
	// cancelled or paused next inputs are checked separately by queues/abort.
	methods := []string{proto.MethodSessionSubmit}
	switch scenario {
	case "Compact", "Reopen", "History":
		methods = append(methods, proto.MethodSessionSubmit+"#2")
	}
	previous := ""
	for _, method := range methods {
		ack := controllerReply[proto.OperationStatus](p, method)
		checkControllerAck(p, ack, "next", "accepted")
		require.That(p.t, ack.OperationID != previous, ack)
		previous = ack.OperationID
		end := controllerNote[proto.OperationStatus](p, "reply:operations.get/"+ack.OperationID)
		state, reason := "completed", ""
		if scenario == "Abort" || scenario == "Failure" {
			state, reason = "failed", "turn_failed"
		}
		checkControllerEnd(p, ack, end, state, reason)
	}
}

func checkControllerEvents(p *piScenarioRun, scenario string, draft proto.SessionMeta) {
	t := p.t
	t.Helper()
	type transition struct {
		Compacting *bool
		Dialogs    []proto.Dialog
	}
	edge := func(label string) transition {
		t.Helper()
		edges := controllerNote[[]transition](p, "patch:"+label)
		require.That(t, len(edges) == 1, label, edges)
		return edges[0]
	}
	dialog := func(show, remove, method, title string) proto.Dialog {
		t.Helper()
		pending := edge(show).Dialogs
		require.That(t, len(pending) == 1 && len(edge(remove).Dialogs) == 0, show, pending)
		d := pending[0]
		require.That(t, d.Method == method && d.Title == title && d.BindingEpoch == draft.BindingEpoch &&
			d.ID != "" && d.Created > 0, d)
		return d
	}
	switch scenario {
	case "Stream":
		first := controllerNote[proto.Snapshot](p, "view:first delta")
		appendPatch := controllerNote[proto.Patch](p, "patch:append")
		id := first.Items[1].ID
		require.That(t, id != "" && appendPatch.Session == p.h && appendPatch.Items == nil &&
			slices.Equal(appendPatch.Deltas, []proto.ItemDelta{{Index: 1, ID: id, Text: " and second"}}), appendPatch)
		for _, label := range []string{"second delta", "thinking", "unclosed write arguments", "execution update", "live success and failure"} {
			s := controllerNote[proto.Snapshot](p, "view:"+label)
			require.That(t, s.Items[1].ID == id, "stream replaced the assistant row", label, s.Items[1].ID)
		}
	case "Workers":
		child := controllerReply[proto.WorkerTranscript](p, proto.MethodSessionWorkerTranscript)
		require.That(t, child.Revision > 0 && !child.Unchanged && !child.Busy && child.Omitted == 0, child)
	case "Dialogs":
		confirm := dialog("approval pending", "confirm removed", "confirm", "Continue?")
		input := dialog("input pending", "input removed", "input", "Your name?")
		require.That(t, confirm.Message == "Approve this step" && input.Placeholder == "type here" && confirm.ID != input.ID, confirm, input)
	case "Queues":
		dialog("queues submitted", "approval removed", "confirm", "Continue native followup?")
		require.That(t, len(controllerNote[[]transition](p, "patch:native dequeue")) == 0, "dequeue disturbed approval")
	case "Compact":
		start, end := edge("compressing").Compacting, edge("compressed").Compacting
		require.That(t, start != nil && *start && end != nil && !*end, "wrong compaction edges")
	case "Model":
		require.That(t, p.v > draft.SelectionVersion && p.view.Meta.SelectedThinking == "low", p.view.Meta.SessionInfo)
	case "Reopen":
		opened := controllerReply[proto.SessionOpened](p, proto.MethodSessionOpen)
		subscribed := controllerNote[proto.Snapshot](p, "view:cold subscribe")
		cold := controllerNote[proto.Snapshot](p, "view:reopened")
		checkCold := func(label string, m proto.SessionInfo) {
			t.Helper()
			require.That(t, m.Session == p.h && m.LogicalID == draft.LogicalID && m.Source == p.owner.ID &&
				m.NativeID == draft.NativeID && m.File == draft.File && m.NativeDelete == (draft.File == ""), label, m)
		}
		checkCold("open", opened.Session)
		checkCold("subscribe", subscribed.Meta.SessionInfo)
		checkCold("reopened", cold.Meta.SessionInfo)
		require.That(t, cold.Items[0].ID == "e0/0" && cold.Items[1].ID == "e1/0", cold.Items)
	case "Idle":
		live := controllerNote[proto.SessionsLive](p, "reply:sessions.live").Sessions[0]
		require.That(t, live.LogicalID == draft.LogicalID && live.NativeID == draft.NativeID && live.File == draft.File &&
			live.Source == p.owner.ID, live)
	}
}
