//go:build unix

package pi

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiSpans(t *testing.T) {
	t.Parallel()
	f := setup(t)
	lines := []any{hdr(f.k.ID, f.cwd), rec("a", "", "a"), rec("b", "a", "b"), rec("c", "b", "c"), rec("other", "a", "sibling")}
	write(t, f.file, lines...)
	spans := []driver.Span{{Through: "a"}, {After: "a", Through: "c"}, {After: "a", Through: "other"}}
	for i := range spans {
		h, e := f.d.ReadHistory(t.Context(), f.k, spans[i])
		require.NoError(t, e)
		spans[i].Fingerprint = h.Fingerprint
	}
	rich := make([]session.ProjectedSpan, len(spans))
	for i, sp := range spans {
		row, e := f.d.ReadProjectedSpan(t.Context(), f.k, sp, session.SnapshotPreparation{})
		require.NoError(t, e)
		rich[i] = row
	}
	require.That(t, rich[1].Items[0].Text == "b" && rich[1].Items[1].Text == "c" && rich[2].Items[0].Text == "sibling", rich)
	lines[1] = rec("a", "", "edited ancestor")
	write(t, f.file, lines...)
	for _, sp := range spans {
		_, e := f.d.ReadHistory(t.Context(), f.k, sp)
		require.That(t, errors.Is(e, driver.ErrHistory), sp, e)
		_, e = f.d.ReadProjectedSpan(t.Context(), f.k, sp, session.SnapshotPreparation{})
		require.That(t, errors.Is(e, driver.ErrHistory), sp, e)
	}
}

func TestMultiBackendPiIdleEvidence(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
			f := setup(t)
			f.setEnv("MOGU_TEST_NATIVE_IDLE", tc.mode)
			b := f.resume(t, t.Context())
			defer b.Close()
			ok, e := b.(driver.IdleChecker).ConfirmIdle(t.Context())
			require.That(t, ok == tc.idle && (e != nil) == tc.invalid, ok, e)
		})
	}
}

func TestPiPublicBranchForHandoff(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	f := setup(t)
	write(t, f.file, hdr(f.k.ID, f.cwd), rec("a", "", "before"), json.RawMessage(`{"id":"c","parentId":"a","type":"compaction","summary":"summary"}`), json.RawMessage(`{"id":"m","parentId":"c","type":"custom","customType":"example.metrics","data":{"version":1,"compactionId":"c","estimated":true,"beforeTokens":80000,"afterTokens":24000}}`))
	for _, sp := range []driver.Span{{After: "a", Through: "c"}, {After: "a", Through: "m"}} {
		row, err := f.d.ReadProjectedSpan(t.Context(), f.k, sp, session.SnapshotPreparation{})
		require.That(t, err == nil && len(row.Items) == 1, row, err)
		item := row.Items[0]
		require.That(t, item.Role == "system" && item.Text == "Context compacted — earlier messages retained\nsummary" && item.Compaction == nil, "private annotation altered native checkpoint", item)
	}
}

func TestPiColdReadProjectedSpanModelFallback(t *testing.T) {
	t.Parallel()
	f := setup(t)
	write(t, f.d.cfg.AgentDir+"/models.json", map[string]any{
		"providers": map[string]any{
			"acme": map[string]any{
				"models": []any{
					map[string]any{"id": "past-model", "name": "Past Display", "contextWindow": 200000},
					map[string]any{"id": "explicit-model", "name": "Explicit Display", "contextWindow": 100000},
				},
			},
		},
	})

	// 1) Active-branch assistant fallback model wins over inactive sibling and nested subagent assistant.
	write(t, f.file,
		hdr(f.k.ID, f.cwd),
		rec("u1", "", "hello"),
		json.RawMessage(`{"type":"message","id":"side","parentId":"u1","message":{"role":"assistant","provider":"acme","model":"wrong-branch","content":"side"}}`),
		json.RawMessage(`{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","provider":"acme","model":"past-model","content":"answer","usage":{"input":1000,"output":200,"totalTokens":1200,"cost":{"total":0.1}}}}`),
		json.RawMessage(`{"type":"message","id":"sub1","parentId":"a1","parentToolCallId":"tool-1","message":{"role":"assistant","provider":"acme","model":"subagent-env","content":"nested"}}`),
		json.RawMessage(`{"type":"message","id":"sub2","parentId":"sub1","message":{"role":"assistant","parentToolCallId":"tool-1","provider":"acme","model":"subagent-msg","content":"nested"}}`),
	)
	whole := session.WholeRoutePreparation(f.k, nil)
	got, err := f.d.ReadProjectedSpan(t.Context(), f.k, driver.Span{}, whole)
	require.NoError(t, err)
	require.That(t, got.Err == nil, got)
	require.Thatf(t, got.Model.Provider == "acme" && got.Model.ID == "past-model" && got.Model.Name == "Past Display" && got.Model.ContextWindow == 200000, "unexpected fallback model: %+v", got.Model)
	require.That(t, got.Stats.ContextWindow == 200000, got.Stats)

	// TimelinePreparation must NOT inherit assistant fallback or local preview hints.
	timelineRow, err := f.d.ReadProjectedSpan(t.Context(), f.k, driver.Span{}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, timelineRow.Model.ID == "" && timelineRow.Model.Provider == "" && timelineRow.Stats.ContextWindow == 0, timelineRow)

	// 2) Explicit model_change overrides earlier assistant fallback model.
	write(t, f.file,
		hdr(f.k.ID, f.cwd),
		rec("u1", "", "hello"),
		json.RawMessage(`{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","provider":"acme","model":"past-model","content":"answer"}}`),
		json.RawMessage(`{"type":"model_change","id":"mc","parentId":"a1","provider":"acme","modelId":"explicit-model"}`),
	)
	got, err = f.d.ReadProjectedSpan(t.Context(), f.k, driver.Span{}, whole)
	require.NoError(t, err)
	require.Thatf(t, got.Model.Provider == "acme" && got.Model.ID == "explicit-model" && got.Model.Name == "Explicit Display" && got.Model.ContextWindow == 100000, "explicit model_change not applied: %+v", got.Model)
}
