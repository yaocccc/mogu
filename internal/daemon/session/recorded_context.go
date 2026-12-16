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

// RouteContext is an immutable continuation of one verified Pi display branch.
// Keep measurements, not a second copy of message bodies or projections.
type RouteContext struct {
	key         driver.NativeKey
	through     string
	fingerprint string
	recorded    *driver.ContextBreakdown
	messages    map[string]routeMessage
}

type routeMessage struct {
	role   string
	counts native.Counts
}

// WithoutRecorded hides a stale estimate while keeping the immutable prefix
// available for a bounded retry. PrepareSpans rechecks its fingerprint.
func (r *RouteContext) WithoutRecorded() *RouteContext {
	if r == nil || r.recorded == nil {
		return r
	}
	prefix := *r
	prefix.recorded = nil
	return &prefix
}

// WholeRoutePreparation is only for a single, unsegmented native owner.
// After alone does not grant access to any preceding message.
func WholeRoutePreparation(key driver.NativeKey, previous *RouteContext) SnapshotPreparation {
	p := TimelinePreparation()
	if key.Kind != "pi" || key.ID == "" {
		return p
	}
	if previous == nil {
		previous = &RouteContext{key: key}
	}
	if previous.key == key {
		p.wholeRoute = previous
	}
	return p
}

// RecordedContext borrows the immutable result only for its displayed owner.
func (r *RouteContext) RecordedContext(key driver.NativeKey, through string) *driver.ContextBreakdown {
	if r == nil || r.key != key || r.through != through {
		return nil
	}
	return r.recorded
}

func (c *snapshotCache) routeContext(entries []entry, index map[string]int, prev *RouteContext, hist driver.History) *RouteContext {
	if !c.replayOK || hist.Through == "" {
		return nil
	}
	result := c.context
	if prev.through != "" {
		result = c.recordedContext(entries, index, prev.messages)
	}
	messages := maps.Clone(prev.messages)
	if messages == nil {
		messages = make(map[string]routeMessage, len(c.messages))
	}
	for id, m := range c.messages {
		messages[id] = routeMessage{m.message.Role, m.counts}
	}
	if result == nil {
		// A verified branch can precede its first declaration. Do not
		// mistake a rejected system patch or checkpoint for that case.
		for _, node := range c.path {
			switch node.Type {
			case "message":
				if m, ok := messages[node.ID]; !ok || m.role == "system" {
					return nil
				}
			case "compaction":
				if len(entries[index[node.ID]].Fields.SystemMessage) != 0 {
					return nil
				}
			}
		}
	}
	return &RouteContext{prev.key, hist.Through, hist.Fingerprint, result, messages}
}

// Only borrow raw data from the same envelope, after validating every parent.
func (c *snapshotCache) recordedContext(entries []entry, index map[string]int, prefix map[string]routeMessage) *driver.ContextBreakdown {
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
						return nil
					}
					n.Summary = summary.Summary
				}
			} else {
				return nil
			}
			if n.Role == "system" || n.Role == "bashExecution" {
				n.Message = e.Message
			}
		}
		path = append(path, n)
	}
	return native.Replay(path)
}
