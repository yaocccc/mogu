package transcript

import "encoding/json"

// Match the wire encoding, including HTML escaping and zero bytes on error.
func jsonBytes(v any) int {
	data, _ := json.Marshal(v)
	return len(data)
}
