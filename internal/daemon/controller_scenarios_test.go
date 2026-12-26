//go:build linux

package daemon_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Each script owns its daemon, observer and native journal. The shared checks
// replay patches on the observer and inspect the writer's actual side effects.
func TestPiControllerScenarios(t *testing.T) {
	t.Parallel()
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
		{"Queues", (*piScenarioRun).queues, []string{"/controller-hold"}},
		{"Abort", (*piScenarioRun).abort, hold},
		{"Compact", (*piScenarioRun).compact, []string{"to compact", "/controller-hold"}},
		{"Fork", (*piScenarioRun).forkTurn, []string{"fork this turn"}},
		{"Commands", (*piScenarioRun).commandsList, nil},
		{"Model", (*piScenarioRun).model, []string{"check model"}},
		{"Reopen", (*piScenarioRun).reopen, []string{"before close", "after reopen"}},
		{"Idle", (*piScenarioRun).idle, []string{"leave this session idle"}},
		{"Failure", (*piScenarioRun).failure, hold},
		{"History", (*piScenarioRun).history, []string{strings.Repeat("a", 1500), strings.Repeat("b", 1500)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Exercise every scenario on the secondary controller path, and run
			// alias parity (file/logical dual addressing, reopen, idle) on first.
			indices := []int{1}
			if tc.name == "NewSend" || tc.name == "Reopen" || tc.name == "Idle" {
				indices = []int{0, 1}
			}
			for _, index := range indices {
				name := "secondary"
				if index == 0 {
					name = "first"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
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
					if tc.name != "Commands" {
						require.That(t, len(p.journal("get_commands")) == 0, "unexpected command discovery")
					}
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
						m.BindingEpoch > 0 && !m.Busy, m.SessionInfo)
					checkControllerReceipts(p, tc.name)
					checkControllerEvents(p, tc.name, draft)
				})
			}
		})
	}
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
		opened.BindingEpoch == draft.BindingEpoch && draft.BindingEpoch > 0, opened, draft.SessionInfo)
}

func checkControllerAck(p *piScenarioRun, ack proto.OperationStatus, intent, state string) {
	p.t.Helper()
	require.That(p.t, ack.State == state && ack.Seq > 0 && ack.OperationID != "" && ack.Intent == intent &&
		ack.LogicalID == p.view.Meta.LogicalID && ack.RouteID == p.pi &&
		ack.Reason == "" && ack.NativeReceipt == "", ack)
}

func checkControllerEnd(p *piScenarioRun, ack, end proto.OperationStatus, state, reason string) {
	p.t.Helper()
	want := ack
	want.Seq, want.State, want.Reason = end.Seq, state, reason
	require.That(p.t, end.Seq > ack.Seq && end == want, ack, end)
}

func checkControllerReceipts(p *piScenarioRun, scenario string) {
	p.t.Helper()
	// Only these scripts deliver a second next turn. The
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
		switch scenario {
		case "Abort":
			state, reason = "failed", "interrupted"
		case "Failure":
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
	case "Dialogs":
		confirm := dialog("approval pending", "confirm removed", "confirm", "Continue?")
		input := dialog("input pending", "input removed", "input", "Your name?")
		require.That(t, confirm.Message == "Approve this step" && input.Placeholder == "type here" && confirm.ID != input.ID, confirm, input)
	case "Queues":
		dialog("queues submitted", "approval removed", "confirm", "Keep working?")
		require.That(t, len(controllerNote[[]transition](p, "patch:cancel next")) == 0, "cancelling next disturbed approval")
	case "Compact":
		start, end := edge("compressing").Compacting, edge("compressed").Compacting
		require.That(t, start != nil && *start && end != nil && !*end, "wrong compaction edges")
	case "Model":
		require.That(t, p.view.Meta.Thinking == "low" && p.view.Meta.Model.ID == "fixture-second", p.view.Meta.SessionInfo)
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
