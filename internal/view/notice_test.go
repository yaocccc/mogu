package view

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestNoticeTextBothLanguages(t *testing.T) {
	applied := NoticeParams{BeforeTokens: 1000, AfterTokens: 400, GenerationMS: 1500, DurationMS: 3000, Path: "ignored"}
	for _, c := range []struct {
		code   string
		p      NoticeParams
		en, zh string
	}{
		{NoticeAutonamed, NoticeParams{Name: "Fix bug", ContextTokens: 1200, DurationMS: 2500}, "Session auto-named: Fix bug [1200 tokens 2.5s]", "会话已自动命名：Fix bug [1200 tokens 2.5s]"},
		{NoticeContextApplied, applied,
			"Context compacted: about 1000 → 400 tokens (down 600, 60.0%); generated in 1.5s, 3.0s in total including the wait for a safe boundary. New messages were kept.",
			"上下文已压缩：约 1000 → 400 tokens（减少 600，60.0%）；生成 1.5s，总耗时 3.0s（含等待安全边界）。新增消息已保留。"},
		{NoticeContextFailed, NoticeParams{DurationMS: 1000, Reason: "超时 timeout"}, "Background context compaction did not finish (1.0s); the current conversation is not affected. Reason: 超时 timeout", "后台上下文压缩未完成（耗时 1.0s），当前对话不受影响。原因：超时 timeout"},
		{NoticeTierSettingsSaved, NoticeParams{Level: "fast"}, "Tier set to fast", "档位已设为 fast"},
		{NoticeTierInvalidLevel, NoticeParams{}, "Tier setting failed: invalid tier", "档位设置失败：无效的档位"},
		{NoticeTierSettingsError, NoticeParams{Message: "disk full"}, "Saving the tier setting failed: disk full", "保存档位设置失败：disk full"},
	} {
		en, ok1 := NoticeText(c.code, c.p, "en")
		zh, ok2 := NoticeText(c.code, c.p, "zh")
		if !ok1 || !ok2 || en != c.en || zh != c.zh {
			t.Errorf("%s:\n en %q\n zh %q", c.code, en, zh)
		}
	}
	_, ok := NoticeText("future.fact", NoticeParams{Message: "x"}, "en")
	require.That(t, !(ok), "unknown code formatted")
	if p, _ := NoticeFacts(NoticeContextApplied, applied); p.Path != "" {
		t.Fatal("facts not filtered")
	}
}
