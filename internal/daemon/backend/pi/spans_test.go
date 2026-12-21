//go:build unix

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiBatchSpans(t *testing.T) {
	f := setup(t)
	lines := []any{hdr(f.k.ID, f.cwd), rec("a", "", "a"), rec("b", "a", "b"), rec("c", "b", "c"), rec("other", "a", "sibling")}
	write(t, f.file, lines...)
	spans := []driver.Span{{Through: "a"}, {After: "a", Through: "c"}, {After: "a", Through: "other"}}
	rows, e := driver.ReadSpans(t.Context(), f.d, f.k, spans)
	require.That(t, e == nil && len(rows) == 3, rows, e)
	for i := range rows {
		spans[i].Fingerprint = rows[i].Fingerprint
	}
	rich, e := f.d.ReadProjectedSpans(t.Context(), f.k, spans, session.SnapshotPreparation{})
	require.That(t, e == nil && len(rich) == 3 && rich[1].Items[0].Text == "b" && rich[1].Items[1].Text == "c" && rich[2].Items[0].Text == "sibling", rich, e)
	lines[1] = rec("a", "", "edited ancestor")
	write(t, f.file, lines...)
	rows, e = f.d.ReadSpans(t.Context(), f.k, spans)
	require.That(t, rows == nil && errors.Is(e, driver.ErrHistory), rows, e)
}

func TestMultiBackendPiIdleEvidence(t *testing.T) {
	for _, tc := range []struct {
		mode          string
		idle, invalid bool
	}{
		{"", true, false},
		{"busy", false, false},
		{"compacting", false, false},
		{"pending", false, false},
		{"malformed", false, true},
		{"negative", false, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := setup(t)
			t.Setenv("MOGU_TEST_NATIVE_IDLE", tc.mode)
			b := f.resume(t, t.Context())
			defer b.Close()
			ok, e := b.(interface {
				ConfirmIdle(context.Context) (bool, error)
			}).ConfirmIdle(t.Context())
			require.That(t, ok == tc.idle && (e != nil) == tc.invalid, ok, e)
		})
	}
}

func TestPiPublicBranchForHandoff(t *testing.T) {
	f := setup(t)
	write(t, f.file, hdr(f.k.ID, f.cwd),
		json.RawMessage(`{"type":"message","id":"u","message":{"role":"user","content":[{"type":"text","text":"question"},{"type":"image","mimeType":"image/png","data":"YWJj"}]}}`),
		rec("sibling", "u", "different branch"),
		json.RawMessage(`{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":[{"type":"thinking","thinking":"private"},{"type":"toolCall","id":"t","name":"worker","arguments":{"prompt":"private"}}]}}`),
		json.RawMessage(`{"type":"message","id":"t","parentId":"a","message":{"role":"toolResult","toolName":"worker","toolCallId":"t","details":{"tasks":[{"objective":"private"}]},"content":[{"type":"text","text":"private"}]}}`),
		json.RawMessage(`{"type":"compaction","id":"c","parentId":"t","summary":"private"}`),
		json.RawMessage(`{"type":"message","id":"answer","parentId":"c","message":{"role":"assistant","content":[{"type":"text","text":"answer"}]}}`))
	h, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{})
	require.NoError(t, err)
	var public []string
	for _, r := range h.Records {
		if strings.TrimSpace(r.Text) != "" && f.d.PublicRecord(f.k, r) {
			public = append(public, r.Text)
		}
	}
	require.That(t, slices.Equal(public, []string{"question", "answer"}), "unexpected Pi handoff records", public)
}

func TestMultiBackendPiBoundedNativeCompaction(t *testing.T) {
	f := setup(t)
	write(t, f.file, hdr(f.k.ID, f.cwd), rec("a", "", "before"), json.RawMessage(`{"id":"c","parentId":"a","type":"compaction","summary":"summary"}`), json.RawMessage(`{"id":"m","parentId":"c","type":"custom","customType":"example.metrics","data":{"version":1,"compactionId":"c","estimated":true,"beforeTokens":80000,"afterTokens":24000}}`))
	rows, err := f.d.ReadProjectedSpans(t.Context(), f.k, []driver.Span{{After: "a", Through: "c"}, {After: "a", Through: "m"}}, session.SnapshotPreparation{})
	require.That(t, err == nil && len(rows) == 2 && len(rows[0].Items) == 1 && len(rows[1].Items) == 1, rows, err)
	for _, row := range rows {
		item := row.Items[0]
		require.That(t, item.Role == "system" && item.Text == "Context compacted — earlier messages retained\nsummary" && item.Compaction == nil, "private annotation altered native checkpoint", item)
	}
}
