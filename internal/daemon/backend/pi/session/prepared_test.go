package session

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

const preparedHistory = `{"entries":[{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"question"}},{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":[{"type":"text","text":"answer"}],"stopReason":"stop"}}],"leafId":"a"}`

func TestPreparedSnapshotIsReusableAcrossOwners(t *testing.T) {
	prepared, err := (SnapshotPreparation{}).Prepare(nil, json.RawMessage(preparedHistory), nil)
	require.NoError(t, err)
	var target State
	target.ApplySnapshot(prepared)
	require.Thatf(t, len(target.Items) == 2 && target.Items[1].Text == "answer", "prepared state wrong: %+v", target.Items)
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
	prepared, err := (SnapshotPreparation{}).Prepare(json.RawMessage(`{"sessionId":"replacement","sessionFile":"replacement.jsonl"}`), bad, nil)
	require.That(t, err != nil && prepared == nil, "invalid history produced a commit candidate")
	state.ApplySnapshot(prepared)
	require.That(t, state.ID == before.ID && state.File == before.File && reflect.DeepEqual(state.Items, beforeItems) && state.leaf == before.leaf, "failed preparation partially replaced existing history")
}

func TestPreparedSnapshotRetainsHistoryOnOptionalStatsError(t *testing.T) {
	var state State
	prepared, err := (SnapshotPreparation{}).Prepare(nil, json.RawMessage(preparedHistory), json.RawMessage(`{"tokens":"invalid"}`))
	require.That(t, err != nil && prepared != nil, "stats failure discarded valid history")
	state.ApplySnapshot(prepared)
	require.That(t, len(state.Items) == 2 && state.Items[1].Text == "answer", "valid history was not adopted")
}

func TestPreparedSnapshotPreservesMetadataOmittedByEndpoints(t *testing.T) {
	var state State
	require.NoError(t, state.LoadState(json.RawMessage(`{"sessionId":"one"}`)))
	state.Stats.Input = 3
	prepared, err := (SnapshotPreparation{}).Prepare(json.RawMessage(`{"sessionId":"one"}`), json.RawMessage(preparedHistory), nil)
	require.NoError(t, err)
	state.Stats.Input = 9
	state.ApplySnapshot(prepared)
	require.That(t, state.Stats.Input == 9 && len(state.Items) == 2, "prepared history overwrote newer metadata omitted by endpoints")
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
		p, err := (SnapshotPreparation{}).Prepare(json.RawMessage(raw), nil, nil)
		require.NoError(t, err)
		_, _, _, ok := p.LiveSettings()
		require.Thatf(t, !ok, "accepted ambiguous live settings: %s", raw)
	}
	p, err := (SnapshotPreparation{}).Prepare(json.RawMessage(`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low"}`), nil, nil)
	require.NoError(t, err)
	provider, model, thinking, ok := p.LiveSettings()
	require.That(t, ok && provider == "p" && model == "m" && thinking == "low", provider, model, thinking, ok)
}
