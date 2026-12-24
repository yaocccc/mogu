package session

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/native"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// snapshotCache is immutable after construction and scoped to one State's most
// recently applied entries snapshot. It retains parsed active-branch messages
// and metadata, not a second copy of the complete RPC payload or a UI snapshot.
// Reconciliation with live records, tool details and state/stats
// still runs for every Prepare/ApplySnapshot pair.
type snapshotCache struct {
	digest   [sha256.Size]byte
	id, file string
	leaf     string
	path     []entry // leaf to root; Message bodies live only in messages
	pathIDs  map[string]bool
	messages map[string]cachedMessage
	context  *driver.ContextBreakdown
	explicit bool // a unique leafId in a complete entries response, not a display fallback
	gap      bool // a readable prefix, not the full native history
	replayOK bool // the entire path fits the context budget, including any prefix
}

type cachedMessage struct {
	digest     [sha256.Size]byte
	message    message
	key        string
	plainText  string
	projection *recordProjection
	counts     native.Counts
	measured   bool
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

// ExplicitLeaf returns the selection from the last loaded entries response.
// Callers must also check freshness: metadata-only updates retain history.
func (s *State) ExplicitLeaf() string {
	c := s.entriesCache
	if c == nil || !c.explicit || c.id != s.ID || c.file != s.File || c.leaf != s.leaf {
		return ""
	}
	return c.leaf
}

func (s *State) parsedSnapshot(raw json.RawMessage) (*snapshotCache, error) {
	digest := sha256.Sum256(raw) // Includes leafId, metadata and every entry body.
	if c := s.entriesCache; c != nil && c.digest == digest && c.id == s.ID && c.file == s.File {
		return c, nil
	}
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
	// Capture by original array position before stripping an optional
	// header. A selected leaf is not authority to cross a session boundary.
	captureSnapshotFields(raw, entries)
	owner := s.ID
	if len(entries) > 0 && entries[0].Type == "session" {
		owner = entries[0].ID
		if owner == "" || s.ID != "" && owner != s.ID {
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
	c, err := s.snapshotFromEntries(entries, leaf, true)
	if err == nil {
		// The local file marker is part of the digest: an otherwise identical
		// complete prefix must not be a cache hit in either direction.
		if v.Incomplete {
			c.disableReplay()
		}
		c.explicit = selected && !v.LeafID.repeated && !v.Incomplete
		c.id, c.gap, c.digest = owner, v.Incomplete, digest
	}
	return c, err
}

// Only called on a fresh cache, never on a shared digest hit.
func (c *snapshotCache) disableReplay() {
	c.context, c.replayOK = nil, false
}

// Native files already contain decoded entries. Sharing branch validation and
// message preparation avoids manufacturing and reparsing an RPC envelope.
func (s *State) snapshotFromEntries(entries []entry, leaf string, presentation bool) (*snapshotCache, error) {
	index, err := entryIndex(entries)
	if err != nil {
		return nil, err
	}
	return s.snapshotFromIndex(entries, leaf, index, nil, "", presentation, presentation, false)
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

func (s *State) snapshotFromIndex(entries []entry, leaf string, index map[string]int, memo map[string]cachedMessage, after string, presentation, measure, ephemeral bool) (*snapshotCache, error) {
	c := &snapshotCache{
		id:       s.ID,
		file:     s.File,
		leaf:     leaf,
		path:     make([]entry, 0, len(entries)),
		pathIDs:  make(map[string]bool, len(entries)),
		messages: make(map[string]cachedMessage, len(entries)),
	}
	remaining, hasSystem := contextByteLimit, false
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
			eligible = remaining >= 0 && len(c.path) < contextEntryLimit && (!e.needsContextFields() || e.Fields != nil)
			hasSystem = hasSystem || (e.Type == "compaction" && e.Fields != nil && len(e.Fields.SystemMessage) > 0)
		}
		if id == after {
			include = false
		} // Authenticate ancestors, but do not prepare their bodies.
		if include && e.Type == "message" {
			msg, ok := memo[id]
			if !ok {
				var err error
				msg, err = s.decodeMessage(e, presentation, eligible, ephemeral)
				if err != nil {
					return nil, fmt.Errorf("entry %s: %w", id, err)
				}
				if memo != nil {
					memo[id] = msg
				}
			}
			c.messages[id] = msg
			hasSystem = hasSystem || msg.message.Role == "system"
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
	if eligible && hasSystem && after == "" {
		c.context = c.recordedContext(entries, index, nil)
	}
	return c, nil
}

// Appending to the branch changes the envelope digest. Unchanged native
// messages can still share their decoded content and record-local projection.
// Never reuse by ID alone, or across a change of session identity.
func (s *State) decodeMessage(e entry, presentation, measure, ephemeral bool) (cachedMessage, error) {
	var msg cachedMessage
	if presentation && !ephemeral {
		msg.digest = sha256.Sum256(e.Message)
		if prev := s.entriesCache; prev != nil && prev.id == s.ID && prev.file == s.File {
			if old, ok := prev.messages[e.ID]; ok && old.digest == msg.digest {
				if measure && !old.measured {
					// A formerly over-budget branch may now fit after navigation.
					old.counts = native.Measure(parseBlocks(old.message.Content))
					old.measured = true
				}
				return old, nil
			}
		}
	}
	err := e.decodeMessage(&msg.message)
	if err == nil && presentation {
		parts, parseErr := parseBlocks(msg.message.Content)
		if measure {
			msg.counts, msg.measured = native.Measure(parts, parseErr), true
		}
		if e.preview != nil && parseErr == nil {
			e.preview.Role, e.preview.StopReason, e.preview.ParentToolCallID = msg.message.Role, msg.message.StopReason, msg.message.ParentToolCallID
			for _, part := range parts {
				if part.Type == "toolCall" {
					e.preview.Content++
				}
			}
		}
		if ephemeral {
			if e.ParentToolCallID == "" && msg.message.ParentToolCallID == "" && (msg.message.Role == "user" || msg.message.Role == "assistant") {
				msg.plainText = plainTextBlocks(parts)
			}
			r := record{id: e.ID, msg: msg.message}
			msg.projection = r.projectBlocks(parts)
			return msg, nil
		}
		msg.key = msg.message.key(parts)
		// When the parse cache was invalidated but the owning branch is
		// still present, reconciliation can reuse the old projection after
		// checking both its display ID and the freshly decoded message key.
		if s.entriesCache == nil && s.pathIDs[e.ID] {
			return msg, nil
		}
		if alias := s.aliases[msg.key]; alias == "" || alias == e.ID {
			r := record{id: e.ID, msg: msg.message}
			msg.projection = r.projectBlocks(parts)
		}
	}
	return msg, err
}
