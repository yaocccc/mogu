package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestSnapshotChangesAndErrorsAreAtomic(t *testing.T) {
	var s State
	require.NoError(t, s.LoadState(json.RawMessage(`{"sessionId":"one","sessionFile":"one.jsonl"}`)))
	require.NoError(t, s.LoadEntries(json.RawMessage(preparedHistory)))
	for _, absent := range []json.RawMessage{nil, {}} {
		require.NoError(t, s.LoadEntries(absent))
		require.That(t, len(s.Items) == 2, "absent history cleared snapshot")
	}
	for name, raw := range map[string]string{
		"invalid-json":    `{"entries":[`,
		"duplicate-id":    strings.Replace(preparedHistory, `"id":"a"`, `"id":"u"`, 1),
		"missing-parent":  strings.Replace(preparedHistory, `"parentId":"u"`, `"parentId":"missing"`, 1),
		"cycle":           strings.Replace(preparedHistory, `"parentId":null`, `"parentId":"a"`, 1),
		"invalid-message": strings.Replace(preparedHistory, `"content":"question"`, `"content":"question","isError":"invalid"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			p, err := (SnapshotPreparation{}).Prepare(nil, json.RawMessage(raw), nil)
			require.That(t, err != nil && p == nil, "bad history prepared a snapshot")
			require.That(t, len(s.Items) == 2 && s.Items[1].Text == "answer", "failed history changed owner")
		})
	}
	changed := json.RawMessage(strings.Replace(preparedHistory, "answer", "changed", 1))
	require.NoError(t, s.LoadEntries(changed))
	require.That(t, s.Items[1].Text == "changed", "same entry id with changed content did not update")
	require.NoError(t, s.LoadEntries(json.RawMessage(strings.Replace(string(changed), `"leafId":"a"`, `"leafId":"u"`, 1))))
	require.That(t, len(s.Items) == 1, "leaf navigation did not update branch")
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[],"leafId":null}`)))
	require.That(t, len(s.records) == 0 && len(s.Items) == 0, "empty snapshot did not replace history")
}

func TestSnapshotExplicitLeaf(t *testing.T) {
	const entries = `{"entries":[{"type":"message","id":"u","message":{"role":"user","content":"question"}}]`
	var s State
	for _, tc := range []struct{ suffix, display, selected string }{
		{`,"leafId":"u"}`, "u", "u"},
		{`}`, "u", ""},
		{`,"leafId":null}`, "", ""},
		{`,"leafId":""}`, "", ""},
		{`,"leafId":null,"leafId":"u"}`, "u", ""},
		{`,"leafId":"u","moguIncomplete":true}`, "u", ""},
		{`,"leafId":"u"}`, "u", "u"},
	} {
		p, err := (SnapshotPreparation{}).Prepare(nil, json.RawMessage(entries+tc.suffix), nil)
		require.NoError(t, err)
		s.ApplySnapshot(p)
		require.That(t, s.leaf == tc.display && s.ExplicitLeaf() == tc.selected, tc.suffix, s.leaf, s.ExplicitLeaf())
	}
	require.NoError(t, s.LoadState(json.RawMessage(`{"sessionId":"other","sessionFile":"other.jsonl"}`)))
	require.That(t, s.ExplicitLeaf() == "", "explicit leaf survived identity change")
}

func TestSnapshotRejectsMissingOrNullEntries(t *testing.T) {
	var s State
	require.NoError(t, s.LoadState(json.RawMessage(`{"sessionId":"one","sessionFile":"one.jsonl"}`)))
	require.NoError(t, s.LoadEntries(json.RawMessage(preparedHistory)))
	for name, raw := range map[string]string{
		"missing":      `{}`,
		"missing-leaf": `{"leafId":null}`,
		"null-entries": `{"entries":null,"leafId":null}`,
		"null":         `null`,
	} {
		t.Run(name, func(t *testing.T) {
			if p, err := (SnapshotPreparation{}).Prepare(nil, json.RawMessage(raw), nil); err == nil || p != nil {
				t.Fatal("response without an entries array prepared a snapshot")
			}
			if err := s.LoadEntries(json.RawMessage(raw)); err == nil {
				t.Fatal("response without an entries array was accepted as empty history")
			}
			require.That(t, len(s.Items) == 2 && s.Items[1].Text == "answer", "rejected response changed loaded history")
		})
	}
	// An explicit empty array remains an authoritative empty history.
	if err := s.LoadEntries(json.RawMessage(`{"entries":[]}`)); err != nil || len(s.Items) != 0 {
		t.Fatalf("explicit empty history: items=%d err=%v", len(s.Items), err)
	}
}
