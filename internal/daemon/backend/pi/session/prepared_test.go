package session

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

const preparedHistory = `{"entries":[{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"question"}},{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":[{"type":"text","text":"answer"}],"stopReason":"stop"}}],"leafId":"a"}`

func TestPreparedSnapshotIsDetachedAndReplaysOnOwner(t *testing.T) {
	var state State
	require.NoError(t, state.LoadEntries(json.RawMessage(preparedHistory)))
	preparation := state.SnapshotPreparation()
	var prepared *PreparedSnapshot
	var prepareErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		prepared, prepareErr = preparation.Prepare(nil, json.RawMessage(preparedHistory), nil)
	})
	// Exercise the original maps, slices and projections concurrently. A
	// caller would reject this result by revision rather than commit it.
	for i := 0; i < 20; i++ {
		state.Apply(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"later"}}`))
	}
	wg.Wait()
	require.NoError(t, prepareErr)
	var target State
	target.ApplySnapshot(prepared)
	require.Thatf(t, len(target.Items) == 2 && target.Items[1].Text == "answer", "prepared state contaminated by later live updates: %+v", target.Items)
	// Adoption must not make the reusable immutable result alias target maps.
	target.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"next"}}`))
	var other State
	other.ApplySnapshot(prepared)
	require.That(t, len(other.Items) == 2, "adopted state mutated the prepared result")
}

func TestPreparedSnapshotFailureIsAtomic(t *testing.T) {
	var state State
	require.NoError(t, state.LoadState(json.RawMessage(`{"sessionId":"original","sessionFile":"original.jsonl"}`)))
	require.NoError(t, state.LoadEntries(json.RawMessage(preparedHistory)))
	before := state
	beforeItems := append([]Item(nil), state.Items...)
	bad := json.RawMessage(strings.Replace(preparedHistory, `"parentId":"u"`, `"parentId":"missing"`, 1))
	prepared, err := state.SnapshotPreparation().Prepare(json.RawMessage(`{"sessionId":"replacement","sessionFile":"replacement.jsonl"}`), bad, nil)
	require.That(t, err != nil && prepared == nil, "invalid history produced a commit candidate")
	state.ApplySnapshot(prepared)
	require.That(t, state.ID == before.ID && state.File == before.File && reflect.DeepEqual(state.Items, beforeItems) && state.leaf == before.leaf, "failed preparation partially replaced existing history")
}

func TestPreparedSnapshotRetainsHistoryOnOptionalStatsError(t *testing.T) {
	var state State
	prepared, err := state.SnapshotPreparation().Prepare(nil, json.RawMessage(preparedHistory), json.RawMessage(`{"tokens":"invalid"}`))
	require.That(t, err != nil && prepared != nil, "stats failure discarded valid history")
	state.ApplySnapshot(prepared)
	require.That(t, len(state.Items) == 2 && state.Items[1].Text == "answer", "valid history was not adopted")
}

func TestPreparedSnapshotPreservesMetadataOmittedByEndpoints(t *testing.T) {
	var state State
	require.NoError(t, state.LoadState(json.RawMessage(`{"sessionId":"one"}`)))
	state.Stats.Input = 3
	prepared, err := state.SnapshotPreparation().Prepare(json.RawMessage(`{"sessionId":"one"}`), json.RawMessage(preparedHistory), nil)
	require.NoError(t, err)
	// These acknowledgements do not change the branch revision. A detached
	// history candidate must not resurrect their older captured metadata.
	state.Stats.Input = 9
	state.ApplySnapshot(prepared)
	require.That(t, state.Stats.Input == 9 && len(state.Items) == 2, "prepared history overwrote newer metadata omitted by endpoints")
}

func TestDetachedStateReplaysWithoutSharingMutableState(t *testing.T) {
	var original State
	require.NoError(t, original.LoadEntries(json.RawMessage(preparedHistory)))
	next := original.Detached()
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := 0; i < 30; i++ {
			next.Apply(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"background"}}`))
			next.Apply(json.RawMessage(`{"type":"tool_execution_start","toolCallId":"background","toolName":"read","args":{"path":"background"}}`))
		}
	})
	for i := 0; i < 30; i++ {
		original.Apply(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"foreground"}}`))
		original.Apply(json.RawMessage(`{"type":"tool_execution_start","toolCallId":"foreground","toolName":"read","args":{"path":"foreground"}}`))
	}
	wg.Wait()
	require.That(t, original.tools["background"].ToolID == "" && next.tools["foreground"].ToolID == "", "detached replay shared mutable owner containers")
	for _, item := range original.Items {
		require.That(t, !strings.Contains(item.Text, "background"), "background replay changed the owner message")
	}
}

func TestPreparedSnapshotNativeIdle(t *testing.T) {
	const base = `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":0`
	for _, tc := range []struct {
		fields string
		idle   bool
	}{
		{"", true},
		{`,"steering":[],"followUp":[ ]`, true},
		{`,"steering":["private"]`, false},
		{`,"followUp":["private"]`, false},
		{`,"steering":["private"],"Steering":[]`, false},
		{`,"followUp":null`, false},
		{`,"pendingMessageCount":0`, false},
	} {
		p, err := (SnapshotPreparation{}).Prepare(json.RawMessage(base+tc.fields+"}"), nil, nil)
		require.NoError(t, err)
		require.That(t, p.Activity().Idle() == tc.idle, tc.fields)
	}
}

func TestPreparedSnapshotLiveSettingsRejectsDuplicateKeys(t *testing.T) {
	for _, raw := range []string{
		`{"model":{"provider":"p","id":"other"},"Model":{"id":"m"},"thinkingLevel":"low"}`,
		`{"model":{"provider":"p","id":"other"},"model":{"provider":"p","id":"m"},"thinkingLevel":"low"}`,
		`{"model":{"provider":"p","id":"other","ID":"m"},"thinkingLevel":"low"}`,
		`{"model":{"provider":"p","id":"other","id":"m"},"thinkingLevel":"low"}`,
		`{"model":{"provider":"other","Provider":"p","id":"m"},"thinkingLevel":"low"}`,
		`{"model":{"provider":"other","provider":"p","id":"m"},"thinkingLevel":"low"}`,
		`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low","ThinkingLevel":"high"}`,
		`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low","thinkingLevel":"high"}`,
	} {
		var state State
		p, err := state.SnapshotPreparation().Prepare(json.RawMessage(raw), nil, nil)
		require.NoError(t, err)
		_, _, _, ok := p.LiveSettings()
		require.Thatf(t, !ok, "accepted ambiguous live settings: %s", raw)
	}
	var state State
	p, err := state.SnapshotPreparation().Prepare(json.RawMessage(`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low"}`), nil, nil)
	require.NoError(t, err)
	provider, model, thinking, ok := p.LiveSettings()
	require.That(t, ok && provider == "p" && model == "m" && thinking == "low", provider, model, thinking, ok)
}

func BenchmarkPreparedSnapshotCommit(b *testing.B) {
	raw := json.RawMessage(strings.Replace(preparedHistory, "answer", strings.Repeat("x", 1<<20), 1))
	var state State
	prepared, err := state.SnapshotPreparation().Prepare(nil, raw, nil)
	require.NoError(b, err)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		state.ApplySnapshot(prepared)
	}
}
