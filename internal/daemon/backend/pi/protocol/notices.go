// Package protocol contains optional third-party UI protocol adapters.
// It is not part of Pi RPC and must never be required for ordinary sessions.
package protocol

import (
	"encoding/json"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
)

const EventPrefix = "pi-goui:event:v1:"

type Event struct {
	Name string          `json:"name"`
	Data json.RawMessage `json:"data"`
}

// DecodeEvent distinguishes extension traffic from ordinary Pi notifications.
func DecodeEvent(message string) (Event, bool) {
	if !strings.HasPrefix(message, EventPrefix) {
		return Event{}, false
	}
	var event Event
	_ = json.Unmarshal([]byte(strings.TrimPrefix(message, EventPrefix)), &event)
	return event, true
}

// Notice formats a known third-party fact in Chinese, the text every
// session.notify has carried. Unknown facts remain ignorable ("").
func Notice(event Event) string {
	code, params, ok := Structured(event)
	if !ok {
		return ""
	}
	text, _ := view.NoticeText(code, params, "zh")
	return text
}

// Structured maps a known third-party fact to a view notice code and only the
// parameters that code needs, so clients can show it in their own language.
// Malformed or unknown facts report false.
func Structured(event Event) (string, view.NoticeParams, bool) {
	var data struct {
		view.NoticeParams
		Code string `json:"code"`
	}
	if json.Unmarshal(event.Data, &data) != nil {
		return "", view.NoticeParams{}, false
	}
	code := event.Name
	switch code {
	case "codex.settings-saved":
		code = view.NoticeTierSettingsSaved
	case "codex.settings-error":
		code = view.NoticeTierSettingsError
		if data.Code == "invalid-level" {
			code = view.NoticeTierInvalidLevel
		}
	case view.NoticeTierSettingsSaved, view.NoticeTierSettingsError, view.NoticeTierInvalidLevel:
		return "", view.NoticeParams{}, false // not extension event names
	}
	params, ok := view.NoticeFacts(code, data.NoticeParams)
	return code, params, ok
}
