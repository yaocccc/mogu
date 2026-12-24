package daemon

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSameSessionMetaMatchesReflectDeepEqual(t *testing.T) {
	tokens, pct := 4200, 12.5
	now := time.Unix(1700000000, 123).UTC()
	base := proto.SessionMeta{
		Actions:           proto.SessionActions{Fork: true, Compact: true, CompactInstructions: true, Commands: true},
		PendingOperations: []proto.OperationStatus{{OperationID: "op-1", LogicalID: "L1", State: "accepted", Seq: 2}},
		QueuedPreviews:    map[string]proto.QueuedPreview{"op-2": {Text: "next", ImageCount: 1}},
		QueuePaused:       true,
		SwitchState:       "waiting",
		Intents:           []string{"steer", "next"},
		SessionInfo: proto.SessionInfo{
			ActiveRoute: "r1", ActiveThinking: "high", BindingEpoch: 2,
			Session: "s1", NativeID: "n1", File: "/tmp/f", Name: "demo", Title: "demo", Cwd: "/work", ProjectCwd: "/proj",
			Phase: proto.PhaseLive, Status: proto.StatusWorking, Error: "", ReadOnly: false, Modified: 1000, WorkingStartedAt: 999,
			Hidden: false, LogicalID: "L1", ParentLogicalID: "L0", Source: "src1", Availability: "available", NativeDelete: true, DeleteAll: "all",
		},
		Busy:       true,
		Compacting: false,
		Model:      view.ModelInfo{ID: "m1", Name: "Model 1", Provider: "p1", ContextWindow: 128000},
		Thinking:   "high",
		Speed:      "fast",
		Stats: view.Stats{
			UserMessages: 1, AssistantMessages: 2, ToolResults: 3, ToolCalls: 4, TotalMessages: 5,
			Input: 10, Output: 20, CacheRead: 30, CacheWrite: 40, Total: 100, Cost: 0.25, HasCost: true,
			ContextTokens: &tokens, ContextPercent: &pct, ContextWindow: 128000,
		},
		Working: view.Working{Active: true, Present: true, Started: now, Ended: now.Add(time.Second), Turn: 2, Input: 10, Output: 20},
		Dialogs: []proto.Dialog{{
			TrustDirectory: "/work", BindingEpoch: 2, ID: "d1", Method: "select", Title: "Pick", Message: "msg",
			Options: []string{"a", "b"},
			Questionnaire: &view.Questionnaire{
				Active: 0, Problem: "p", Submit: "ok",
				Questions: []view.Question{{
					Question: "q?", Label: "l", Options: []string{"x"}, MultiSelect: true,
					Answer: &view.QuestionAnswer{Choices: []string{"x"}, Custom: []string{"y"}},
				}},
			},
			Placeholder: "ph", Prefill: "pf", TimeoutMS: 5000, Created: 100, Raw: json.RawMessage(`{"k":1}`),
		}},
		Statuses:     map[string]string{"k": "v"},
		Widgets:      []proto.Widget{{Key: "w1", Lines: []string{"line"}, Placement: "aboveEditor"}},
		Extensions:   []proto.ExtensionView{{Key: "e1", Renderer: "r", Revision: 1, Data: json.RawMessage(`{}`)}},
		Git:          &view.GitStatus{Branch: "main", Modified: 1, LinesKnown: true},
		MessageCount: 7,
	}

	cloneMeta := func(src proto.SessionMeta) proto.SessionMeta {
		b, err := json.Marshal(src)
		require.NoError(t, err)
		var out proto.SessionMeta
		require.NoError(t, json.Unmarshal(b, &out))
		out.Working.Started, out.Working.Ended = src.Working.Started, src.Working.Ended
		return out
	}

	same := cloneMeta(base)
	require.That(t, sameSessionMeta(&base, &same) == reflect.DeepEqual(&base, &same) && sameSessionMeta(&base, &same), "identical clone mismatch")

	// Verify every top-level field of proto.SessionMeta is sensitive to change.
	typ := reflect.TypeOf(proto.SessionMeta{})
	for i := range typ.NumField() {
		f := typ.Field(i)
		mutated := cloneMeta(base)
		fv := reflect.ValueOf(&mutated).Elem().Field(i)
		fv.Set(reflect.Zero(f.Type))
		want := reflect.DeepEqual(&base, &mutated)
		got := sameSessionMeta(&base, &mutated)
		require.Thatf(t, got == want, "field %s: sameSessionMeta=%v reflect=%v", f.Name, got, want)
	}

	// Verify nil vs empty slice/map semantics match reflect.DeepEqual.
	var nilSlice, emptySlice proto.SessionMeta
	emptySlice.Intents = []string{}
	require.That(t, sameSessionMeta(&nilSlice, &emptySlice) == reflect.DeepEqual(&nilSlice, &emptySlice), "nil vs empty slice mismatch")
	var nilMap, emptyMap proto.SessionMeta
	emptyMap.Statuses = map[string]string{}
	require.That(t, sameSessionMeta(&nilMap, &emptyMap) == reflect.DeepEqual(&nilMap, &emptyMap), "nil vs empty map mismatch")
}

func TestSameToolDisplayMatchesReflectDeepEqual(t *testing.T) {
	pct := 50.0
	checked := true
	base := &view.ToolDisplay{
		Plugin: "demo", Expanded: true, GenericDetail: true,
		Title: []view.PluginSpan{{Text: "Run", Bold: true}},
		Badge: []view.PluginSpan{{Text: "ok", Tone: "success"}},
		Timer: &view.DisplayTimer{StartedAt: 10, FinishedAt: 20},
		Blocks: []view.DisplayBlock{{
			Key: "b1", Tone: "accent", Percent: &pct, ResetAt: 30,
			Table:  [][]string{{"a", "b"}},
			Tabs:   []view.DisplayTab{{Key: "t1", Title: "T", Blocks: []view.DisplayBlock{{Kind: "text", Text: "x"}}}},
			Action: &view.DisplayAction{ID: "act", Label: "Go", Icon: "play"},
			Kind:   "section", Label: "L", Text: "T",
			Spans: []view.PluginSpan{{Text: "s"}},
			Rows: []view.DisplayRow{{
				Key: "r1", Checked: &checked, Action: &view.DisplayAction{ID: "ra", Label: "Do"},
				Actions: []view.DisplayAction{{ID: "s1", Label: "S"}},
				Spans:   []view.PluginSpan{{Text: "rs"}}, Meta: []view.PluginSpan{{Text: "m"}},
				Marker: []view.PluginSpan{{Text: "*"}}, MarkerLabel: "star", Hint: []view.PluginSpan{{Text: "h"}},
				Timer: &view.DisplayTimer{StartedAt: 1}, Collapsed: true,
				Blocks: []view.DisplayBlock{{Kind: "line", Text: "nested"}},
			}},
			Blocks: []view.DisplayBlock{{Kind: "code", Text: "1+1"}}, Collapsed: true, Omitted: 2,
		}},
		Detail: []view.DisplayBlock{{Kind: "output", Text: "done"}},
	}
	b, err := json.Marshal(base)
	require.NoError(t, err)
	var copyDisp view.ToolDisplay
	require.NoError(t, json.Unmarshal(b, &copyDisp))
	require.That(t, sameToolDisplay(base, &copyDisp), "identical display mismatch")

	typ := reflect.TypeOf(view.ToolDisplay{})
	for i := range typ.NumField() {
		var mutated view.ToolDisplay
		require.NoError(t, json.Unmarshal(b, &mutated))
		reflect.ValueOf(&mutated).Elem().Field(i).Set(reflect.Zero(typ.Field(i).Type))
		want := reflect.DeepEqual(base, &mutated)
		got := sameToolDisplay(base, &mutated)
		require.Thatf(t, got == want, "ToolDisplay.%s: got=%v want=%v", typ.Field(i).Name, got, want)
	}
}

func TestReplayInPlacePreservesCapturedSnapshotAndPatches(t *testing.T) {
	h := newHandle(&Server{}, "", t.TempDir())
	h.routes.stableN = 64
	for i := range h.routes.stableN {
		h.state.Items = append(h.state.Items, session.Item{ID: strconv.Itoa(i), Role: "assistant", Text: "hist", MessageIndex: i + 1})
	}
	h.state.Items = append(h.state.Items,
		session.Item{ID: "live0", Role: "assistant", Text: "a"},
		session.Item{ID: "live1", Role: "assistant", Text: "b"},
	)
	h.publish()
	basePtr := &h.snapshot.Items[0]

	p := &peer{ctx: t.Context(), out: make(chan outgoing, 4)}
	client := h.subscribeTestPeer(p, proto.SessionRef{})
	require.That(t, client.Items[len(client.Items)-2].Text == "a" && client.Items[len(client.Items)-1].Text == "b")

	// Unshared in-place edit followed by captureSnapshot before publish must still return the pre-edit snapshot.
	require.That(t, h.prepareInPlace(64, h.state.Items), "expected in-place edit on unshared snapshot")
	h.state.Items[64].Text = "a!"
	h.state.Items[65].Text = "b!"
	mid := h.captureSnapshot()
	require.That(t, mid.Items[64].Text == "a" && mid.Items[65].Text == "b", "captureSnapshot observed unpublished in-place edit")

	// Publish emits deltas for 64 & 65 without cloning the verified prefix.
	h.publish()
	patch := receiveWindowPatch(t, p)
	require.That(t, patch.Items == nil && len(patch.Deltas) == 2 && patch.Deltas[0].Text == "!" && patch.Deltas[1].Text == "!", patch)
	require.That(t, &h.snapshot.Items[0] == basePtr, "unexpected full-slice clone on unshared replay")
	require.That(t, mid.Items[64].Text == "a" && mid.Items[65].Text == "b", "captured snapshot mutated after publish")

	// Once captureSnapshot pins the live snapshot, in-place mutation is refused and detach clones safely.
	pinned := h.captureSnapshot()
	require.That(t, !h.prepareInPlace(64, h.state.Items), "allowed in-place edit on shared snapshot")
	h.detachStreamItems(64, 0)
	h.state.Items[64].Text = "a!!"
	h.publish()
	require.That(t, pinned.Items[64].Text == "a!" && h.snapshot.Items[64].Text == "a!!", "shared snapshot mutated")

	// Verify stable ID index rejects duplicates against verified prefix.
	idx, _ := h.streamItem(driver.Event{Kind: driver.MessageUpdated, ItemID: "10", Text: "dup", Display: &driver.DisplayUpdate{}})
	require.That(t, idx == -1, "accepted duplicate stable item ID", idx)
	idx, _ = h.streamItem(driver.Event{Kind: driver.MessageUpdated, ItemID: "brand-new", Text: "ok", Display: &driver.DisplayUpdate{}})
	require.That(t, idx == len(h.state.Items), "wrong index for new stream item", idx)
}

func TestAdvanceRestoresOldItemsOnReallocatedNoOpRollback(t *testing.T) {
	var p sessionProjection
	items := []view.Item{{ID: "0", Role: "assistant", Text: "orig"}}
	meta := proto.SessionMeta{SessionInfo: proto.SessionInfo{Session: "s1"}}
	_, changed := p.advance(&meta, items, session.ItemChange{}, false)
	require.That(t, changed)

	oldBacking := p.snapshot.Items
	require.That(t, p.prepareInPlace(0, oldBacking))
	oldBacking[0].Text = "mutated-in-place"

	// Pass a distinct backing array matching the original snapshot so advance returns no-op.
	reallocated := []view.Item{{ID: "0", Role: "assistant", Text: "orig"}}
	_, changed = p.advance(&meta, reallocated, session.ItemChange{}, false)
	require.That(t, !changed, "expected no-op rollback when reallocated slice matches original")
	require.That(t, oldBacking[0].Text == "orig", "old backing array not restored on reallocated rollback", oldBacking[0].Text)
	require.That(t, p.snapshot.Items[0].Text == "orig", "snapshot corrupted on rollback")
}

func TestContainsFold(t *testing.T) {
	require.That(t, containsFold("HelloWorld", "world"))
	require.That(t, containsFold("src/Main.GO", "main.go"))
	require.That(t, !containsFold("short", "longer"))
	require.That(t, containsFold("中文/Path", "中文/path"))
	require.That(t, containsFold("Über", "über"))
	require.That(t, !containsFold("alpha", "beta"))
}

func TestJSONStringContentLen(t *testing.T) {
	// Every single byte 0x00..0xff (including control chars, HTML chars, DEL, invalid UTF-8)
	for b := range 256 {
		s := string([]byte{byte(b)})
		want := len(marshal(s)) - 2
		got := jsonStringContentLen(s)
		require.Thatf(t, got == want, "byte 0x%02x: got %d, want %d (marshaled=%s)", b, got, want, marshal(s))
	}
	cases := []string{
		"",
		"plain ascii 123",
		`"quotes"\backslash\n\r\t\b\f` + "\x00\x08\x0c\x1f<script>&</script>",
		"中文🚀日本語\u2028line\u2029para",
		"mixed\x80invalid\xffutf8\xc0\xafend",
	}
	for _, s := range cases {
		want := len(marshal(s)) - 2
		got := jsonStringContentLen(s)
		require.Thatf(t, got == want, "%q: got %d, want %d", s, got, want)
	}
}
