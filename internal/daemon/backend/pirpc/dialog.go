package pirpc

import "encoding/json"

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
