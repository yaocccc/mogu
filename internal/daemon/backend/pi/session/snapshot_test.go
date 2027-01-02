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
		"missing-leaf":    `{"entries":[],"leafId":"missing"}`,
		"self-cycle":      `{"entries":[{"id":"a","parentId":"a"}],"leafId":"a"}`,
		"bad-compaction":  `{"entries":[{"type":"compaction","id":"old","parentId":null,"summary":"invalid"},{"type":"message","id":"bad","parentId":"old","message":"not a message object"}],"leafId":"bad"}`,
	} {
		t.Run(name, func(t *testing.T) {
			err := s.LoadEntries(json.RawMessage(raw))
			require.That(t, err != nil, "bad history accepted")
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
	for _, tc := range []struct{ suffix, selected string }{
		{`,"leafId":"u"}`, "u"},
		{`}`, ""},
		{`,"leafId":null}`, ""},
		{`,"leafId":""}`, ""},
		{`,"leafId":null,"leafId":"u"}`, ""},
		{`,"leafId":"u","moguIncomplete":true}`, ""},
	} {
		got, err := ExplicitLeaf(json.RawMessage(entries+tc.suffix), "")
		require.NoError(t, err)
		require.That(t, got == tc.selected, tc.suffix, got)
	}
	_, err := ExplicitLeaf(json.RawMessage(`{"entries":[{"type":"session","id":"other"},{"type":"message","id":"u","message":{"role":"user","content":"question"}}],"leafId":"u"}`), "mine")
	require.That(t, err != nil, "explicit leaf accepted wrong header owner")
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
			if _, err := ExplicitLeaf(json.RawMessage(raw), ""); err == nil {
				t.Fatal("ExplicitLeaf accepted response without entries array")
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
