package daemon

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
)

// The canonical projection includes live results and restored history, not
// child execution events. Never cross a handoff into a previous segment.
func (h *handle) toolDetails(d *plugin.BackendSubscription) json.RawMessage {
	segment := ""
	if h.segmented() {
		segment = h.routes.displaySegment
		if segment == "" || h.routes.displayKey.Kind != d.Driver {
			return nil
		}
	} else if kind := h.coldMember.Key.Kind; kind != "" && kind != d.Driver {
		return nil
	}
	for i := len(h.state.Items) - 1; i >= 0; i-- {
		item := &h.state.Items[i]
		if item.SegmentID != segment || item.Role == "history_gap" {
			break
		}
		if item.Role == "tool" && item.ToolName == d.Tool && item.HasResult && !item.Running && !item.Error {
			if len(item.Details) > pirpc.MaxToolDetails {
				return nil
			}
			return item.Details
		}
	}
	return nil
}

// Only the latest successful call is authoritative. Missing or invalid fields
// clear the view rather than resurrecting stale data from a previous call.
func (s *extensionStream) projectTool(details json.RawMessage) {
	if bytes.Equal(s.details, details) {
		return
	}
	s.details = details
	data := mapToolFields(details, s.decl.Fields)
	if !bytes.Equal(data, s.view.Data) {
		s.view = proto.ExtensionView{Key: s.decl.Key, Renderer: s.decl.Renderer, Revision: s.view.Revision + 1, Data: data}
	}
}

func mapToolFields(details json.RawMessage, fields map[string]string) json.RawMessage {
	var root map[string]json.RawMessage
	if !utf8.Valid(details) || json.Unmarshal(details, &root) != nil {
		return nil
	}
	out := make(map[string]json.RawMessage, len(fields))
	for field, path := range fields {
		parts := strings.Split(strings.TrimPrefix(path, "details."), ".")
		value := root[parts[0]]
		for _, part := range parts[1:] {
			var obj map[string]json.RawMessage
			if json.Unmarshal(value, &obj) != nil {
				return nil
			}
			value = obj[part]
		}
		if value == nil {
			return nil
		}
		out[field] = value
	}
	data, err := json.Marshal(out)
	if err != nil || !pirpc.ValidExtensionData(data) {
		return nil
	}
	return data
}
