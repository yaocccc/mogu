package session

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func metadataPreviewFile(t *testing.T, records ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "metadata.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(previewHeader+strings.Join(records, "\n")+"\n"), 0600))
	return path
}

func readMetadataPreview(t *testing.T, path string) PreviewInfo {
	t.Helper()
	_, meta, err := PreviewFileMetadata(path)
	require.NoError(t, err)
	return meta
}

func TestBlankSessionThinkingRefusesIncompleteResume(t *testing.T) {
	path := metadataPreviewFile(t)
	require.NoError(t, os.WriteFile(path, []byte(previewHeader+`{"type":"message"`), 0600))
	readMetadataPreview(t, path) // the saved prefix is still displayable
	_, err := BlankSessionThinking(path)
	require.That(t, err != nil, "allowed writer startup on a partial record")
}

func TestBlankSessionThinkingUsesOnlyMetadataOnCurrentBranch(t *testing.T) {
	const first = `{"type":"thinking_level_change","id":"one","parentId":null,"thinkingLevel":"low"}`
	const next = `{"type":"thinking_level_change","id":"two","parentId":"one","thinkingLevel":"high"}`
	const message = `{"type":"message","id":"msg","parentId":"two","message":{"role":"user","content":"question"}}`
	const branch = `{"type":"session_info","id":"other","parentId":"one","name":"empty branch"}`
	for _, tc := range []struct {
		entries []string
		want    string
	}{
		{nil, ""},
		{[]string{first, next}, "high"},
		{[]string{first, next, message}, ""},
		{[]string{first, next, message, branch}, "low"},
	} {
		got, err := BlankSessionThinking(metadataPreviewFile(t, tc.entries...))
		require.Thatf(t, got == tc.want && err == nil, "entries %v: got %q, %v; want %q", tc.entries, got, err, tc.want)
	}
}

func TestPreviewMetadataColdAndPreloaded(t *testing.T) {
	path := metadataPreviewFile(t,
		`{"type":"model_change","id":"m0","parentId":null,"provider":"old-provider","modelId":"old-model"}`,
		`{"type":"thinking_level_change","id":"thinking0","parentId":"m0","thinkingLevel":"high"}`,
		`{"type":"message","id":"u","parentId":"thinking0","message":{"role":"user","content":"question"}}`,
		`{"type":"message","id":"a0","parentId":"u","message":{"role":"assistant","provider":"old-provider","model":"old-model","content":[{"type":"toolCall","id":"call","name":"read","arguments":{"path":"x"}}],"usage":{"input":100,"output":10,"cacheRead":20,"cacheWrite":5,"cost":{"total":0.5}}}}`,
		`{"type":"model_change","id":"wrong-model","parentId":"a0","provider":"wrong","modelId":"wrong"}`,
		`{"type":"message","id":"wrong-answer","parentId":"wrong-model","message":{"role":"assistant","provider":"wrong","model":"wrong","content":"other branch","usage":{"input":1000,"output":100,"cacheRead":200,"cacheWrite":50,"cost":{"total":4}}}}`,
		`{"type":"model_change","id":"m1","parentId":"a0","provider":"openai-codex","modelId":"saved-model"}`,
		`{"type":"thinking_level_change","id":"thinking1","parentId":"m1","thinkingLevel":"off"}`,
		`{"type":"message","id":"result","parentId":"thinking1","message":{"role":"toolResult","toolCallId":"call","toolName":"read","content":"result","usage":{"input":3,"output":2,"cacheRead":1,"cacheWrite":0,"cost":{"total":0.125}}}}`,
		`{"type":"usage","id":"usage","parentId":"result","usage":{"input":7,"output":4,"cacheRead":2,"cacheWrite":1,"cost":{"total":0.125}}}`,
		`{"type":"compaction","id":"compact","parentId":"usage","summary":"compacted","usage":{"input":11,"output":6,"cacheRead":4,"cacheWrite":2,"cost":{"total":0.25}}}`,
		`{"type":"branch_summary","id":"branch","parentId":"compact","summary":"branched","usage":{"input":13,"output":8,"cacheRead":6,"cacheWrite":3,"cost":{"total":0.5}}}`,
		`{"type":"message","id":"answer","parentId":"branch","message":{"role":"assistant","provider":"openai-codex","model":"saved-model","content":"saved answer","stopReason":"stop","usage":{"input":200,"output":20,"cacheRead":40,"cacheWrite":10,"totalTokens":271,"cost":{"total":1}}}}`,
	)
	cold := readMetadataPreview(t, path)
	require.Thatf(t, cold.Model == (ModelInfo{Provider: "openai-codex", ID: "saved-model"}) && cold.Thinking == "off", "wrong branch/model/thinking or stale model limits: %+v %q", cold.Model, cold.Thinking)
	wantTokens := 271
	wantStats := Stats{
		UserMessages: 1, AssistantMessages: 3, ToolResults: 1, ToolCalls: 1, TotalMessages: 5,
		Input: 1334, Output: 150, CacheRead: 273, CacheWrite: 71, Total: 1828,
		Cost: 6.5, HasCost: true, ContextTokens: &wantTokens,
	}
	require.Thatf(t, reflect.DeepEqual(cold.Stats, wantStats), "wrong native totals: stats=%+v", cold.Stats)
}

func TestPreviewModelFallbackAndExplicitChange(t *testing.T) {
	answer := `{"type":"message","id":"a","parentId":null,"message":{"role":"assistant","provider":"saved-provider","model":"saved-model","content":"answer"}}`
	for _, tc := range []struct {
		name     string
		extra    []string
		model    ModelInfo
		thinking string
	}{
		{name: "assistant fallback", model: ModelInfo{ID: "saved-model", Provider: "saved-provider"}},
		{name: "new model after answer", extra: []string{`{"type":"model_change","id":"m","parentId":"a","provider":"new-provider","modelId":"new-model"}`}, model: ModelInfo{ID: "new-model", Provider: "new-provider"}},
		{name: "only active branch", extra: []string{
			`{"type":"model_change","id":"wrong","parentId":"a","provider":"wrong","modelId":"wrong"}`,
			`{"type":"thinking_level_change","id":"wrong-thinking","parentId":"wrong","thinkingLevel":"xhigh"}`,
			`{"type":"session_info","id":"leaf","parentId":"a","name":"active"}`,
		}, model: ModelInfo{ID: "saved-model", Provider: "saved-provider"}},
		{name: "last thinking wins", extra: []string{
			`{"type":"thinking_level_change","id":"high","parentId":"a","thinkingLevel":"high"}`,
			`{"type":"thinking_level_change","id":"off","parentId":"high","thinkingLevel":"off"}`,
		}, model: ModelInfo{ID: "saved-model", Provider: "saved-provider"}, thinking: "off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := metadataPreviewFile(t, append([]string{answer}, tc.extra...)...)
			got := readMetadataPreview(t, path)
			require.Thatf(t, got.Model == tc.model && got.Thinking == tc.thinking, "got model=%+v thinking=%q", got.Model, got.Thinking)
		})
	}
}

func TestPreviewContextRequiresCurrentReliableUsage(t *testing.T) {
	answer := `{"type":"message","id":"a","parentId":null,"message":{"role":"assistant","content":"answer","usage":{"input":100,"output":10,"cacheRead":5,"cacheWrite":2,"cost":{"total":0}}}}`
	compact := `{"type":"compaction","id":"c","parentId":"a","summary":"small context"}`
	for _, tc := range []struct {
		name   string
		extra  []string
		tokens int // Negative means unknown, not zero.
	}{
		{name: "latest usage", tokens: 117},
		{name: "metadata leaves context intact", extra: []string{`{"type":"session_info","id":"s","parentId":"a","name":"new name"}`}, tokens: 117},
		{name: "trailing user", extra: []string{`{"type":"message","id":"u","parentId":"a","message":{"role":"user","content":"next question"}}`}, tokens: -1},
		{name: "trailing tool", extra: []string{`{"type":"message","id":"r","parentId":"a","message":{"role":"toolResult","toolCallId":"t","content":"new output"}}`}, tokens: -1},
		{name: "compacted", extra: []string{compact}, tokens: -1},
		{name: "context edited", extra: []string{`{"type":"context_edit","id":"edit","parentId":"a","edits":[]}`}, tokens: -1},
		{name: "after compaction", extra: []string{compact, `{"type":"message","id":"after","parentId":"c","message":{"role":"assistant","content":"after","usage":{"input":12,"output":3,"cacheRead":2,"cacheWrite":1}}}`}, tokens: 18},
		{name: "error after compaction", extra: []string{compact, `{"type":"message","id":"after","parentId":"c","message":{"role":"assistant","stopReason":"error","content":"failed","usage":{"input":12000,"output":30}}}`}, tokens: -1},
		{name: "aborted", extra: []string{`{"type":"message","id":"after","parentId":"a","message":{"role":"assistant","stopReason":"aborted","content":"stopped","usage":{"input":12000,"output":30}}}`}, tokens: -1},
		{name: "zero usage", extra: []string{`{"type":"message","id":"after","parentId":"a","message":{"role":"assistant","content":"no billable response","usage":{"input":0,"output":0}}}`}, tokens: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := metadataPreviewFile(t, append([]string{answer}, tc.extra...)...)
			meta := readMetadataPreview(t, path)
			got := meta.Stats.ContextTokens
			require.Thatf(t, (tc.tokens >= 0 || got == nil) && (tc.tokens < 0 || (got != nil && *got == tc.tokens)), "context=%v, want %d", got, tc.tokens)
			require.That(t, meta.Stats.ContextWindow == 0 && meta.Stats.ContextPercent == nil, "preview fabricated model limits or context percentage")
		})
	}
}

func TestPreviewMalformedModelDoesNotCountUsage(t *testing.T) {
	path := metadataPreviewFile(t, `{"type":"message","id":"x","message":{"role":"assistant","model":42,"content":"readable","usage":{"output":20}}}`)
	meta := readMetadataPreview(t, path)
	require.That(t, meta.Stats.TotalMessages == 1 && meta.Stats.AssistantMessages == 0 && meta.Stats.Output == 0, "malformed metadata counted", meta.Stats)
}

func TestPreviewMetadataAbsentOrMalformedDoesNotLeakOrHideHistory(t *testing.T) {
	for _, record := range []string{
		`{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"readable"}}`,
		`{"type":"message","id":"a","parentId":null,"message":{"role":"assistant","content":"readable","usage":{"input":"unknown"}}}`,
	} {
		path := metadataPreviewFile(t, record)
		meta := readMetadataPreview(t, path)
		require.Thatf(t, meta.Model == (ModelInfo{}) && meta.Thinking == "" && meta.Stats.ContextTokens == nil && meta.Stats.ContextPercent == nil && meta.Stats.ContextWindow == 0, "unknown metadata leaked: %+v", meta)
	}
}
