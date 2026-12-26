package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/native"
)

// parsedBranch holds the validated active branch and decoded messages from one
// entries response or native history file. It is never cached across refreshes.
type parsedBranch struct {
	id       string
	leaf     string
	path     []entry // leaf to root; Message bodies live only in messages
	pathIDs  map[string]bool
	messages map[string]decodedMessage
	explicit bool // a unique leafId in a complete entries response, not a display fallback
	gap      bool // a readable prefix, not the full native history
	replayOK bool // the entire path fits the context budget, including any prefix
}

type decodedMessage struct {
	message    message
	key        string
	plainText  string
	projection *recordProjection
	counts     native.Counts
}

func plainTextBlocks(parts []content) string {
	var first string
	var b strings.Builder
	for _, p := range parts {
		if p.Type != "text" || p.Text == "" {
			continue
		}
		if first == "" {
			first = p.Text
			continue
		}
		if b.Len() == 0 {
			b.WriteString(first)
		}
		b.WriteString(p.Text)
	}
	if b.Len() > 0 {
		return b.String()
	}
	return first
}

// Preserve the last value for display, but never trust a repeated cursor.
type snapshotLeaf struct {
	raw      json.RawMessage
	repeated bool
}

func (l *snapshotLeaf) UnmarshalJSON(raw []byte) error {
	l.repeated = l.raw != nil
	return l.raw.UnmarshalJSON(raw)
}

// ExplicitLeaf validates a get_entries response without projecting display
// items and returns the explicitly selected leaf ID when unique and complete.
func ExplicitLeaf(raw json.RawMessage, expectID string) (string, error) {
	parsed, err := parseEntriesEnvelope(raw, expectID, false)
	if err != nil {
		return "", err
	}
	if !parsed.explicit || (parsed.id != "" && expectID != "" && parsed.id != expectID) {
		return "", nil
	}
	return parsed.leaf, nil
}

func parsedSnapshot(raw json.RawMessage, expectID string) (*parsedBranch, error) {
	return parseEntriesEnvelope(raw, expectID, true)
}

func parseEntriesEnvelope(raw json.RawMessage, expectID string, presentation bool) (*parsedBranch, error) {
	var v struct {
		Entries    *[]entry     `json:"entries"`
		LeafID     snapshotLeaf `json:"leafId"`
		Incomplete bool         `json:"moguIncomplete"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if v.Entries == nil {
		// Only an explicit array (possibly empty) is an authoritative history.
		// A missing or null field must not replace what is already loaded.
		return nil, errors.New("session snapshot has no entries array")
	}
	entries := *v.Entries
	var leaf string
	if len(v.LeafID.raw) != 0 {
		if err := json.Unmarshal(v.LeafID.raw, &leaf); err != nil {
			return nil, err
		}
	}
	owner := expectID
	if len(entries) > 0 && entries[0].Type == "session" {
		owner = entries[0].ID
		if owner == "" || expectID != "" && owner != expectID {
			return nil, errors.New("session snapshot header mismatch")
		}
		entries = entries[1:]
	}
	last, selected := "", false
	for i := range entries {
		e := &entries[i]
		if e.Type == "session" {
			entries, v.Incomplete = entries[:i], true
			if leaf != "" && !selected {
				leaf = last // only the saved prefix belongs to this owner
			}
			break
		}
		if e.ID != "" {
			last, selected = e.ID, selected || e.ID == leaf
		}
	}
	if len(v.LeafID.raw) == 0 {
		leaf = last
	}
	c, err := snapshotFromEntries(entries, leaf, presentation, false)
	if err == nil {
		c.explicit = selected && !v.LeafID.repeated && !v.Incomplete
		c.id, c.gap = owner, v.Incomplete
	}
	return c, err
}

// Native files already contain decoded entries. Sharing branch validation and
// message preparation avoids manufacturing and reparsing an RPC envelope.
func snapshotFromEntries(entries []entry, leaf string, presentation, withPreview bool) (*parsedBranch, error) {
	index, err := entryIndex(entries)
	if err != nil {
		return nil, err
	}
	return snapshotFromIndex(entries, leaf, index, "", presentation, false, false, withPreview, 0, 0)
}

func entryIndex(entries []entry) (map[string]int, error) {
	index := make(map[string]int, len(entries))
	for i, e := range entries {
		if e.ID != "" {
			if _, exists := index[e.ID]; exists {
				return nil, fmt.Errorf("duplicate session entry %s", e.ID)
			}
			index[e.ID] = i
		}
	}
	return index, nil
}

func snapshotFromIndex(entries []entry, leaf string, index map[string]int, after string, presentation, measure, ephemeral, withPreview bool, maxBytes, maxEntries int) (*parsedBranch, error) {
	c := &parsedBranch{
		leaf:     leaf,
		path:     make([]entry, 0, len(entries)),
		pathIDs:  make(map[string]bool, len(entries)),
		messages: make(map[string]decodedMessage, len(entries)),
	}
	if maxBytes <= 0 {
		maxBytes = contextByteLimit
	}
	if maxEntries <= 0 {
		maxEntries = contextEntryLimit
	}
	remaining := maxBytes
	eligible := measure && presentation
	include := true
	for id := c.leaf; id != ""; {
		if c.pathIDs[id] {
			return nil, fmt.Errorf("cycle in session branch at %s", id)
		}
		c.pathIDs[id] = true
		i, ok := index[id]
		if !ok {
			return nil, fmt.Errorf("missing session entry %s", id)
		}
		e := entries[i]
		if eligible {
			remaining -= e.contextBytes()
			// A skipped checkpoint or edit must invalidate the whole replay,
			// not silently restore an earlier system declaration.
			eligible = remaining >= 0 && len(c.path) < maxEntries && (!e.needsContextFields() || e.Fields != nil)
		}
		if id == after {
			include = false
		} // Authenticate ancestors, but do not prepare their bodies.
		if include && e.Type == "message" {
			msg, preview, err := decodeMessage(e, presentation, eligible, ephemeral, withPreview)
			if err != nil {
				return nil, fmt.Errorf("entry %s: %w", id, err)
			}
			if preview != nil {
				entries[i].preview, e.preview = preview, preview
			}
			c.messages[id] = msg
		}
		e.Fields = nil
		e.Message = nil
		c.path = append(c.path, e)
		if e.ParentID == nil {
			break
		}
		id = *e.ParentID
	}
	c.replayOK = eligible
	return c, nil
}

func decodeMessage(e entry, presentation, measure, ephemeral, withPreview bool) (decodedMessage, *previewMessage, error) {
	var msg decodedMessage
	preview, err := e.decodeMessage(&msg.message, withPreview)
	if err != nil {
		return msg, nil, err
	}
	if !presentation {
		if preview != nil {
			preview.Role, preview.StopReason, preview.ParentToolCallID = msg.message.Role, msg.message.StopReason, msg.message.ParentToolCallID
			if preview.Content.UnmarshalJSON(msg.message.Content) != nil {
				preview = nil
			}
		}
		return msg, preview, nil
	}
	parts, parseErr := parseBlocks(msg.message.Content)
	if measure {
		msg.counts = native.Measure(parts, parseErr)
	}
	if preview != nil {
		if parseErr == nil {
			preview.Role, preview.StopReason, preview.ParentToolCallID = msg.message.Role, msg.message.StopReason, msg.message.ParentToolCallID
			for _, part := range parts {
				if part.Type == "toolCall" {
					preview.Content++
				}
			}
		} else {
			preview = nil
		}
	}
	if ephemeral {
		if e.ParentToolCallID == "" && msg.message.ParentToolCallID == "" && (msg.message.Role == "user" || msg.message.Role == "assistant") {
			msg.plainText = plainTextBlocks(parts)
		}
	} else {
		msg.key = msg.message.key(parts)
	}
	r := record{id: e.ID, msg: msg.message}
	msg.projection = r.projectBlocks(parts)
	return msg, preview, nil
}
