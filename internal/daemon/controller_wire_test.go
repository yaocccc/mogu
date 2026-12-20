//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Each script runs unmodified in two isolated daemons. The only routing
// input that changes is which configured instance owns the selected route.
type piScenarioRun struct {
	edgeFixture
	t        *testing.T
	h        string
	v        uint64
	second   string
	owner    daemon.BackendConfig
	observer *wire
	view     proto.Snapshot
	out      map[string]any
	changes  []json.RawMessage
	path     string
}

func piScenarioDaemon(t *testing.T, scenario string, index int) *piScenarioRun {
	t.Helper()
	cfg := edgeBackendConfig(t)
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	t.Setenv("MOGU_TEST_NATIVE_EVENTS", "1")
	first := cfg.BackendConfigs[0]
	other := first
	other.ID, other.Root = "secondary", filepath.Join(cfg.Cwd, "secondary")
	require.NoError(t, os.Mkdir(other.Root, 0700))
	cfg.BackendConfigs = []daemon.BackendConfig{first, other}
	provider := "test"
	if scenario == "Speed" {
		provider = "openai-codex"
		if index == 1 {
			slices.Reverse(cfg.BackendConfigs)
		}
	}
	for _, instance := range cfg.BackendConfigs {
		writeJSON(t, filepath.Join(instance.Root, "models.json"), map[string]any{"providers": map[string]any{provider: map[string]any{"models": []any{
			map[string]any{"id": "fixture-model", "reasoning": true, "thinkingLevelMap": map[string]any{"minimal": nil}},
			map[string]any{"id": "fixture-second", "reasoning": true, "thinkingLevelMap": map[string]any{"minimal": nil}},
		}}}})
	}
	switch scenario {
	case "Workers":
		daemon.EnableWorkerUsageExample(t, &cfg)
	case "Idle":
		cfg.IdleTimeout = 150 * time.Millisecond
	case "Speed":
		t.Setenv("MOGU_TEST_FAST", "1")
	}
	f, stop := recoveryDaemon(t, cfg)
	p := &piScenarioRun{t: t, edgeFixture: edgeFixture{fixture: f, cfg: cfg, w: f.connect(t), stop: stop}, observer: f.connect(t), out: map[string]any{}}
	p.owner = cfg.BackendConfigs[index]
	owner := p.owner.ID
	preview := callResult[proto.ModelsPreviewResult](p.w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	for _, r := range preview.Routes {
		if r.BackendID != owner || !r.Available {
			continue
		}
		if scenario == "Speed" && (r.Model == "fixture-model" || r.Model == "fixture-second") {
			require.That(t, r.SharedSpeed && slices.Equal(r.Speeds, []string{"normal", "fast", "ultrafast"}), r)
		}
		switch r.Model {
		case "fixture-model":
			p.pi = r.RouteID
		case "fixture-second":
			p.second = r.RouteID
		}
	}
	require.That(t, p.pi != "" && p.second != "" && p.pi != p.second, preview)
	return p
}

func piScenarioFixture(t *testing.T, scenario string, index int) *piScenarioRun {
	t.Helper()
	p := piScenarioDaemon(t, scenario, index)
	var opened proto.SessionOpened
	err := p.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: p.root, CreationID: "create", RouteID: p.pi}, &opened)
	require.That(t, err == nil && opened.Session.Session != "", err, opened)
	i := opened.Session
	p.path = p.s.ExecutionPath(i.Session)
	p.watch(i.Session)
	m := p.view.Meta
	require.That(t, m.SelectedRoute == p.pi && m.LogicalID != "" && m.LogicalID == i.LogicalID, m)
	return p
}

func (p *piScenarioRun) watch(h string) json.RawMessage {
	p.h = h
	var raw json.RawMessage
	p.view, raw = p.snapshot(p.observer)
	p.v = p.view.Meta.SelectionVersion
	p.observer.events = nil
	return raw
}

// Retain the wire object for comparison, including explicit zeroes and
// unknown fields. Decoding is only for synchronization and client replay.
func (p *piScenarioRun) snapshot(w *wire) (proto.Snapshot, json.RawMessage) {
	raw := callResult[json.RawMessage](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: p.h})
	var s proto.Snapshot
	require.NoError(p.t, json.Unmarshal(raw, &s))
	return s, raw
}

// The request peer can re-subscribe; the observer never does. Advance only
// through pushed events, using the client's continuity, index and ID checks.
// Polling is not evidence that an update was pushed.
func (p *piScenarioRun) check(label string, ready func(proto.Snapshot) bool) proto.Snapshot {
	p.t.Helper()
	p.changes = nil
	var s proto.Snapshot
	var raw json.RawMessage
	waitFor(p.t, 5*time.Second, label, func() bool {
		s, raw = p.snapshot(p.w)
		return (s.Meta.Phase != proto.PhaseLive || s.Meta.Availability == "available") && ready(s)
	})
	// Also compare ordered edges within a checkpoint. Metadata can be
	// republished unchanged, so capture transitions, not frame counts.
	var edges []any
	for p.view.Revision < s.Revision {
		if len(p.observer.events) == 0 {
			p.observer.read()
			continue
		}
		f := p.observer.events[0]
		p.observer.events = p.observer.events[1:]
		if f.Event != proto.EventSessionPatch {
			continue
		}
		var patch proto.Patch
		require.NoError(p.t, json.Unmarshal(f.Data, &patch))
		if patch.Session == p.h {
			if patch.Items != nil || len(patch.Deltas) > 0 {
				p.changes = append(p.changes, f.Data)
			}
			before := p.view.Meta
			require.NoError(p.t, p.view.Apply(patch))
			if patch.Meta != nil {
				if before.Compacting != patch.Meta.Compacting {
					edges = append(edges, map[string]any{"compacting": patch.Meta.Compacting})
				}
				if stringify(before.Dialogs) != stringify(patch.Meta.Dialogs) {
					var data struct{ Meta map[string]json.RawMessage }
					require.NoError(p.t, json.Unmarshal(f.Data, &data))
					edge := map[string]any{}
					if v, ok := data.Meta["dialogs"]; ok {
						edge["dialogs"] = v
					}
					edges = append(edges, edge)
				}
			}
		}
	}
	// Once published, both subscribers must see exactly the same content.
	if stringify(p.view) != stringify(s) {
		p.t.Fatalf("%s: replay %s != snapshot %s", label, stringify(p.view), stringify(s))
	}
	p.note("patch:"+label, edges)
	p.note("view:"+label, raw)
	return s
}

func (p *piScenarioRun) note(key string, value any) {
	var copy any
	require.NoError(p.t, json.Unmarshal([]byte(stringify(value)), &copy))
	name := key
	for n := 2; ; n++ {
		if _, found := p.out[name]; !found {
			p.out[name] = copy
			return
		}
		name = fmt.Sprintf("%s#%d", key, n)
	}
}

func (p *piScenarioRun) call(method string, params, result any) *proto.Error {
	p.t.Helper()
	var raw json.RawMessage
	err := p.w.wait(p.w.send(method, params), &raw)
	if err != nil {
		p.note("reply:"+method, map[string]any{"error": err})
	} else {
		p.note("reply:"+method, map[string]any{"result": raw})
		if result != nil {
			require.NoError(p.t, json.Unmarshal(raw, result))
		}
	}
	return err
}

func (p *piScenarioRun) submit(id, intent, text string) (proto.OperationStatus, *proto.Error) {
	var op proto.OperationStatus
	err := p.call(proto.MethodSessionSubmit, proto.SubmitParams{Session: p.h, RouteID: p.pi,
		ExpectedSelectionVersion: &p.v, OperationID: id, Intent: intent, Text: text}, &op)
	return op, err
}

func (p *piScenarioRun) awaitOp(id, state string) proto.OperationStatus {
	p.t.Helper()
	var op proto.OperationStatus
	var raw json.RawMessage
	waitFor(p.t, 5*time.Second, id+" "+state, func() bool {
		raw = callResult[json.RawMessage](p.w, proto.MethodOperationsGet, proto.OperationRef{OperationID: id})
		op = proto.OperationStatus{}
		require.NoError(p.t, json.Unmarshal(raw, &op))
		require.That(p.t, (op.State != "failed" || state == "failed") && (op.State != "completed" || state != "failed"), id, op)
		return op.State == state
	})
	p.note("reply:operations.get/"+id, raw)
	return op
}

func (p *piScenarioRun) hold() {
	p.t.Helper()
	op, err := p.submit("run", "next", "/controller-hold")
	require.That(p.t, err == nil && op.State == "accepted", err, op)
	// Have the fixture announce the persisted user entry. Wait for the
	// published identity rather than racing the draft's background probe.
	p.emit(`{"type":"entry_appended"}`)
	p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Availability == "available" && s.Meta.Busy && slices.Contains(s.Meta.Intents, "steer")
	})
}

func (p *piScenarioRun) emit(lines ...string) {
	p.t.Helper()
	p.control(p.t, p.piControlRef(p.t), lines...)
}

// Busy and the final message ordinal can both settle before readback. The
// Wait for the controller's persisted user cursor.
func (p *piScenarioRun) historyReady(s proto.Snapshot, user, last int) bool {
	if s.Meta.Busy || len(s.Items) < user || s.Items[len(s.Items)-1].MessageIndex != last {
		return false
	}
	// From the second turn on this fixture has a confirmed selection.
	// Settlement may precede the asynchronous eligibility readback.
	if user > 1 && (!s.Meta.Actions.Commands || !s.Meta.Actions.Compact || !s.Meta.Actions.CompactInstructions) {
		return false
	}
	wantID := fmt.Sprintf("e%d/0", user-1)
	u := s.Items[user-1]
	return u.Role == "user" && u.MessageIndex == user && u.ID == wantID
}

func (p *piScenarioRun) turn(id, text string) proto.Snapshot {
	p.t.Helper()
	return p.turnAt(id, text, 1)
}

func (p *piScenarioRun) turnAt(id, text string, user int) proto.Snapshot {
	p.t.Helper()
	return p.turnSpeed(id, text, user, "")
}

func (p *piScenarioRun) turnSpeed(id, text string, user int, speed string) proto.Snapshot {
	p.t.Helper()
	var op proto.OperationStatus
	err := p.call(proto.MethodSessionSubmit, proto.SubmitParams{Session: p.h, RouteID: p.pi,
		ExpectedSelectionVersion: &p.v, OperationID: id, Intent: "next", Text: text, Speed: speed}, &op)
	require.That(p.t, err == nil && op.State == "accepted", err, op)
	p.awaitOp(id, "completed")
	s := p.check(id, func(s proto.Snapshot) bool {
		n := len(s.Items)
		return p.historyReady(s, user, user+1) && n >= 2 &&
			s.Items[n-2].Text == text && s.Items[n-1].Text == "Fixture prompt completed"
	})
	require.That(p.t, s.Meta.Source == p.owner.ID, s.Meta)
	// A live alias and get_entries can both look right even if persistence
	// failed. Check this fixture's actual native branch independently.
	rows := edgeRows(p.t, p.writerFile())
	require.That(p.t, len(rows) == user+2 && rows[0]["type"] == "session" && rows[0]["cwd"] == p.root, "wrong saved branch", len(rows))
	for j, want := range []struct{ role, text string }{{"user", text}, {"assistant", "Fixture prompt completed"}} {
		r := rows[user+j]
		msg, _ := r["message"].(map[string]any)
		var parent any
		if user+j > 1 {
			parent = rows[user+j-1]["id"]
		}
		require.That(p.t, r["type"] == "message" && r["id"] == fmt.Sprintf("e%d", user+j-1) && r["parentId"] == parent &&
			msg["role"] == want.role && stringify(msg["content"]) == stringify([]map[string]string{{"type": "text", "text": want.text}}),
			"wrong persisted", want.role, "message", user+j)
	}
	return s
}

// Observe the fake writer's actual --session, not the representation
// of a path in a reply. Only inspect files inside its sandbox.
func (p *piScenarioRun) writerFile() string {
	p.t.Helper()
	starts := p.journal("start")
	require.That(p.t, len(starts) > 0, "no writer")
	args := starts[len(starts)-1]["argv"].([]any)
	i := slices.Index(args, any("--session"))
	require.That(p.t, i >= 0 && i+1 < len(args), args)
	file := args[i+1].(string)
	rel, err := filepath.Rel(filepath.Join(p.owner.Root, "sessions"), file)
	require.That(p.t, err == nil && filepath.IsLocal(rel), args, p.owner.Root)
	return file
}

func (p *piScenarioRun) newSend() {
	p.turn("first", "new session")
	require.That(p.t, len(p.journal("start")) == 1, "unexpected number of writers")
	_, prompts := p.piCalls(p.t)
	require.That(p.t, slices.Equal(prompts, []string{"new session"}), prompts)
}

func (p *piScenarioRun) forkTurn() {
	s := p.turn("fork", "fork this turn")
	p.verifyFork(s, 1)
}

func (p *piScenarioRun) commandsList() {
	// Startup also queries get_commands to discover optional extensions.
	before := len(p.journal("get_commands"))
	var result proto.CommandsResult
	err := p.call(proto.MethodSessionCommands, proto.SessionRef{Session: p.h}, &result)
	_, inputs := p.piCalls(p.t)
	require.That(p.t, len(inputs) == 0, inputs)
	calls := p.journal("get_commands")
	require.That(p.t, err == nil && slices.Equal(result.Commands, []proto.Command{{Name: "pi-ui-rpc", Source: "extension"}}) &&
		len(calls) == before+1, "expected one native command discovery", err, result, before, len(calls))
}

func (p *piScenarioRun) compact() {
	var accepted []string
	compact := func(instructions string) {
		err := p.call(proto.MethodSessionCompact, proto.CompactParams{Session: p.h, Instructions: instructions}, nil)
		require.That(p.t, err == nil, err)
		accepted = append(accepted, instructions)
	}
	compact("")
	compact("Keep the checklist")
	p.turn("before", "to compact")
	denied := p.call(proto.MethodSessionCompact, proto.CompactParams{Session: p.h, Instructions: "Keep the checklist"}, nil)
	require.That(p.t, denied != nil && denied.Reason == "logical_session_required", "unconfirmed settings must fence compaction", denied)
	var actual []string
	for _, c := range p.journal("compact") {
		instructions, _ := c["customInstructions"].(string)
		actual = append(actual, instructions)
	}
	require.That(p.t, slices.Equal(actual, accepted), actual, accepted)
	p.hold()
	p.emit(`{"type":"compaction_start"}`, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"compressing"}}`)
	started := p.check("compressing", piScenarioText("compressing"))
	require.That(p.t, len(started.Items) == 4, started.Items)
	streamed := started.Items[3]
	require.That(p.t, streamed.Role == "assistant" && streamed.MessageIndex == 4 && streamed.Text == "compressing" && streamed.ID != "", streamed)
	p.emit(`{"type":"compaction_end"}`, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"compressed"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	ended := p.check("compressed", p.controlSettled(3, 4))
	require.That(p.t, len(ended.Items) == 4, ended.Items)
	final := ended.Items[3]
	require.That(p.t, final.Role == "assistant" && final.Text == "compressed" && final.ID == streamed.ID, streamed, final)
	if !started.Meta.Compacting || ended.Meta.Compacting {
		p.t.Errorf("compacting: got %t -> %t, want true -> false", started.Meta.Compacting, ended.Meta.Compacting)
	}
}

func (p *piScenarioRun) model() {
	var selection proto.SelectionResult
	err := p.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: p.h, RouteID: p.second, Thinking: "low", ExpectedSelectionVersion: &p.v}, &selection)
	require.That(p.t, err == nil, err)
	p.pi, p.v = p.second, selection.SelectionVersion
	m := p.turn("switch", "check model").Meta
	applied := p.journal("settings_at_prompt")
	require.That(p.t, len(applied) == 1 && applied[0]["model"] == "fixture-second" && applied[0]["thinking"] == "low", applied)
	if m.Model.Provider != "test" || m.Model.ID != "fixture-second" || m.Thinking != "low" {
		p.t.Errorf("after switch: effective model = %+v, thinking = %q, want test/fixture-second low", m.Model, m.Thinking)
	}
}

func (p *piScenarioRun) speed() {
	var before, after []proto.SpeedState
	require.That(p.t, p.call(proto.MethodSpeedList, nil, &before) == nil && len(before) == 2, before)
	var chosen proto.SpeedState
	err := p.call(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: p.owner.ID, Level: "fast"}, &chosen)
	require.That(p.t, err == nil && chosen.BackendID == p.owner.ID && chosen.Level == "fast", chosen, err)
	require.That(p.t, p.call(proto.MethodSpeedList, nil, &after) == nil && len(after) == 2, after)
	for i, v := range before {
		require.That(p.t, v.Level == "normal" && v.Revision > 0, v)
		if v.BackendID == p.owner.ID {
			require.That(p.t, chosen.Revision > v.Revision && after[i] == chosen, before, after)
		} else {
			require.That(p.t, after[i] == v, "unrelated instance changed", before, after)
		}
	}
	s := p.turn("fast", "check speed")
	applied := p.journal("settings_at_prompt")
	require.That(p.t, s.Meta.Speed == "fast" && len(applied) == 1 && applied[0]["fast"] == "fast", s.Meta.Speed, applied)
}

func (p *piScenarioRun) journal(kind string) []map[string]any {
	var matches []map[string]any
	for _, r := range edgeRows(p.t, filepath.Join(p.root, "wire.jsonl")) {
		if c, ok := r["command"].(map[string]any); ok && c["type"] == kind {
			matches = append(matches, c)
		} else if r["kind"] == kind {
			matches = append(matches, r)
		}
	}
	return matches
}
