package session

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/native"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// RecordedContext borrows the last complete branch's immutable estimate, not
// live deltas. Callers must not modify the result, its map or its slice.
func (s *State) RecordedContext() *driver.ContextBreakdown {
	c := s.entriesCache
	// A cold owner adopts the validated header identity after ApplySnapshot.
	// LoadState invalidates the entire cache on subsequent identity changes.
	if c == nil || c.leaf != s.leaf || (c.id != "" && c.id != s.ID) || (c.file != "" && c.file != s.File) {
		return nil
	}
	return c.context
}

func (e *entry) contextBytes() int {
	n := len(e.ID) + len(e.Type) + len(e.Message) + len(e.Summary)
	if f := e.Fields; f != nil {
		n += len(f.Content) + len(f.SystemMessage) + len(f.FirstKeptEntryID) + len(f.TargetID) + len(f.Replacement)
	}
	return n
}

type routeMessage struct {
	role   string
	counts native.Counts
}

// A continuation retains only measured messages, not raw bodies. A nil
// continuation at a non-root cursor is proof of identity, not replay data.
func (c *snapshotCache) routeContext(entries []entry, index map[string]int, prev map[string]routeMessage, after, through string) (*driver.ContextBreakdown, any) {
	if !c.replayOK || through == "" || after != "" && prev == nil {
		return nil, nil
	}
	result := c.context
	if after != "" || result == nil {
		var ok bool
		result, ok = c.replayPrefix(entries, index, prev)
		if !ok {
			return nil, nil
		}
	}
	messages := maps.Clone(prev)
	if messages == nil {
		messages = make(map[string]routeMessage, len(c.messages))
	}
	for id, m := range c.messages {
		messages[id] = routeMessage{m.message.Role, m.counts}
	}
	return result, messages
}

// Only borrow raw data from the same envelope, after validating every parent.
func (c *snapshotCache) recordedContext(entries []entry, index map[string]int, prefix map[string]routeMessage) *driver.ContextBreakdown {
	result, _ := c.replayPrefix(entries, index, prefix)
	return result
}

func (c *snapshotCache) replayPrefix(entries []entry, index map[string]int, prefix map[string]routeMessage) (*driver.ContextBreakdown, bool) {
	path := make([]native.Entry, 0, len(c.path))
	for _, node := range slices.Backward(c.path) {
		e := &entries[index[node.ID]]
		n := native.Entry{ID: e.ID, Type: e.Type, Summary: e.Summary}
		if e.Fields != nil {
			n.Fields = *e.Fields
		}
		if e.Type == "message" {
			if m, ok := c.messages[e.ID]; ok {
				n.Role, n.Summary, n.Counts = m.message.Role, m.message.Summary, m.counts
			} else if m, ok := prefix[e.ID]; ok {
				n.Role, n.Counts = m.role, m.counts
				// Only summary roles need this text. Borrow it from the
				// authenticated envelope rather than retaining it in the prefix.
				if m.role == "branchSummary" || m.role == "compactionSummary" {
					var summary struct{ Summary string }
					if json.Unmarshal(e.Message, &summary) != nil {
						return nil, false
					}
					n.Summary = summary.Summary
				}
			} else {
				return nil, false
			}
			if n.Role == "system" || n.Role == "bashExecution" {
				n.Message = e.Message
			}
		}
		path = append(path, n)
	}
	return native.ReplayPrefix(path)
}
