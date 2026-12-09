package tui

import (
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// localizedNotice shows a known notice code in the client's language. Plain
// notices, unknown codes and older daemons (no code) keep Message unchanged.
func localizedNotice(v proto.Notify, lang i18n.Language) string {
	if v.Code == "" {
		return v.Message
	}
	var params view.NoticeParams
	if v.Params != nil {
		params = *v.Params
	}
	if text, ok := view.NoticeText(v.Code, params, string(lang)); ok {
		return text
	}
	return v.Message
}
