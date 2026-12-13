package session

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
)

// snapshotCache is immutable after construction and scoped to one State's most
// recently applied entries snapshot. It retains parsed active-branch messages
// and metadata, not a second copy of the complete RPC payload or a UI snapshot.
// Reconciliation with live records, tool details, state/stats and extensions
// still runs for every Prepare/ApplySnapshot pair.
type snapshotCache struct {
	digest   [sha256.Size]byte
	id, file string
	leaf     string
	path     []entry // leaf to root; Message bodies live only in messages
	pathIDs  map[string]bool
	messages map[string]cachedMessage
}

type cachedMessage struct {
	digest     [sha256.Size]byte
	message    message
	key        string
	projection *recordProjection
}

func (s *State) parsedSnapshot(raw json.RawMessage) (*snapshotCache, error) {
	digest := sha256.Sum256(raw) // Includes leafId, metadata and every entry body.
	if c := s.entriesCache; c != nil && c.digest == digest && c.id == s.ID && c.file == s.File {
		return c, nil
	}
	var v struct {
		Entries *[]entry        `json:"entries"`
		LeafID  json.RawMessage `json:"leafId"`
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
	leaf := ""
	if len(v.LeafID) == 0 {
		for _, e := range entries {
			if e.Type != "session" && e.ID != "" {
				leaf = e.ID
			}
		}
	} else if string(v.LeafID) != "null" {
		if err := json.Unmarshal(v.LeafID, &leaf); err != nil {
			return nil, err
		}
	}
	c, err := s.snapshotFromEntries(entries, leaf)
	if err == nil {
		c.digest = digest
	}
	return c, err
}

// Native files already contain decoded entries. Sharing branch validation and
// message preparation avoids manufacturing and reparsing an RPC envelope.
func (s *State) snapshotFromEntries(entries []entry, leaf string) (*snapshotCache, error) {
	index, err := entryIndex(entries)
	if err != nil {
		return nil, err
	}
	return s.snapshotFromIndex(entries, leaf, index, nil, "", true)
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

func (s *State) snapshotFromIndex(entries []entry, leaf string, index map[string]int, memo map[string]cachedMessage, after string, presentation bool) (*snapshotCache, error) {
	c := &snapshotCache{id: s.ID, file: s.File, leaf: leaf, pathIDs: make(map[string]bool), messages: make(map[string]cachedMessage)}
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
		if id == after {
			include = false
		} // Authenticate ancestors, but do not prepare their bodies.
		if include && e.Type == "message" {
			msg, ok := memo[id]
			if !ok {
				var err error
				msg, err = s.decodeMessage(e, presentation)
				if err != nil {
					return nil, fmt.Errorf("entry %s: %w", id, err)
				}
				if memo != nil {
					memo[id] = msg
				}
			}
			c.messages[id] = msg
		}
		e.Message = nil
		c.path = append(c.path, e)
		if e.ParentID == nil {
			break
		}
		id = *e.ParentID
	}
	return c, nil
}

// Appending to the branch changes the envelope digest. Unchanged native
// messages can still share their decoded content and record-local projection.
// Never reuse by ID alone, or across a change of session identity.
func (s *State) decodeMessage(e entry, presentation bool) (cachedMessage, error) {
	var msg cachedMessage
	if presentation {
		msg.digest = sha256.Sum256(e.Message)
		if prev := s.entriesCache; prev != nil && prev.id == s.ID && prev.file == s.File {
			if old, ok := prev.messages[e.ID]; ok && old.digest == msg.digest {
				return old, nil
			}
		}
	}
	err := e.decodeMessage(&msg.message)
	if err == nil && presentation {
		parts, parseErr := parseBlocks(msg.message.Content)
		if e.preview != nil && parseErr == nil {
			e.preview.Role, e.preview.StopReason = msg.message.Role, msg.message.StopReason
			for _, part := range parts {
				if part.Type == "toolCall" {
					e.preview.Content++
				}
			}
		}
		msg.key = msg.message.key(parts)
		if alias := s.aliases[msg.key]; alias == "" || alias == e.ID {
			r := record{id: e.ID, msg: msg.message}
			msg.projection = r.projectBlocks(parts)
		}
	}
	return msg, err
}
