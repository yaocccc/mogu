package pirpc

import (
	"encoding/json"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// DialogTitle distinguishes public questionnaires from extension-internal UI.
func DialogTitle(native string) (title string, internal bool) {
	if native == "pi-goui:ask-question:v1" {
		return driver.QuestionnaireTitle, false
	}
	return native, strings.HasPrefix(native, "pi-goui:")
}

// DialogDisplay retains public fields including explicit empty values,
// never the native reply key or extension-private data.
func DialogDisplay(raw json.RawMessage) json.RawMessage {
	var display struct {
		Type        json.RawMessage `json:"type,omitempty"`
		Method      json.RawMessage `json:"method,omitempty"`
		Title       json.RawMessage `json:"title,omitempty"`
		Message     json.RawMessage `json:"message,omitempty"`
		Options     json.RawMessage `json:"options,omitempty"`
		Placeholder json.RawMessage `json:"placeholder,omitempty"`
		Prefill     json.RawMessage `json:"prefill,omitempty"`
		Timeout     json.RawMessage `json:"timeout,omitempty"`
	}
	if json.Unmarshal(raw, &display) != nil {
		return nil
	}
	var native string
	if json.Unmarshal(display.Title, &native) == nil {
		if title, _ := DialogTitle(native); title != native {
			display.Title, _ = json.Marshal(title)
		}
	}
	data, _ := json.Marshal(display)
	return data
}
