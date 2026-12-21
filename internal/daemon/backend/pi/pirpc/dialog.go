package pirpc

import (
	"encoding/json"
	"regexp"
)

// Versioned machine envelopes are not ordinary notifications or approvals.
// Never interpret the private protocol of an installed extension.
var machineEnvelope = regexp.MustCompile(`^[a-zA-Z0-9._-]+:[a-zA-Z0-9._-]+:v[0-9]+(:|$)`)

func InternalDialog(title string) bool {
	return machineEnvelope.MatchString(title)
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
	data, _ := json.Marshal(display)
	return data
}
