package tui

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// Two clients see one known daemon fact in their own languages; plain,
// unknown and older-daemon notices keep the daemon's Message.
func TestLocalizedNoticePerClient(t *testing.T) {
	t.Parallel()
	known := proto.Notify{Level: "info", Message: "Worker 设置保存失败：disk full", Code: view.NoticeWorkerSettingsError, Params: &view.NoticeParams{Message: "disk full"}}
	if got := localizedNotice(known, i18n.English); got != "Saving Worker settings failed: disk full" {
		t.Fatalf("english: %q", got)
	}
	if got := localizedNotice(known, i18n.Chinese); got != known.Message {
		t.Fatalf("chinese: %q", got)
	}
	noParams := proto.Notify{Message: "Worker 设置已保存，后续任务立即生效", Code: view.NoticeWorkerSettingsSaved}
	if got := localizedNotice(noParams, i18n.English); got != "Worker settings saved; they apply to the next tasks" {
		t.Fatalf("no params: %q", got)
	}
	for _, v := range []proto.Notify{
		{Message: "上下文已压缩 plain text"},
		{Message: "from a newer daemon", Code: "future.fact", Params: &view.NoticeParams{Message: "x"}},
	} {
		if got := localizedNotice(v, i18n.English); got != v.Message {
			t.Fatalf("fallback changed: %q", got)
		}
	}

	en, _ := modelFixture(t)
	zh, _ := modelFixture(t)
	en.setLanguage(i18n.English)
	zh.setLanguage(i18n.Chinese)
	data, _ := json.Marshal(known)
	for _, m := range []*Model{en, zh} {
		_, err := m.event(proto.Frame{Event: proto.EventSessionNotify, Data: data})
		require.NoError(t, err)
	}
	require.Thatf(t, en.toast.text == "Saving Worker settings failed: disk full" && zh.toast.text == known.Message, "toasts: %q / %q", en.toast.text, zh.toast.text)
}
