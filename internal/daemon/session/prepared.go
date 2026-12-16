package session

import (
	"encoding/json"
	"maps"
	"slices"
)

// SnapshotPreparation owns detached containers and immutable record versions.
// It never contains an extension capability and can be used outside the UI loop.
// Capturing it must happen on the State's owning goroutine.
type SnapshotPreparation struct {
	base         State
	wholeRoute   *RouteContext // explicit single-route grant, never inferred from a span
	intervalGaps bool          // only an explicitly read-only, multi-segment projection may omit a failed interval
}

// TimelinePreparation requests per-interval errors. Identity, input scanning,
// duplicate IDs, cancellation and file-version failures still reject the batch.
func TimelinePreparation() SnapshotPreparation { return SnapshotPreparation{intervalGaps: true} }

// PreparedSnapshot is a single snapshot result, not a cache. Its internals are
// private so callers cannot mutate records while another goroutine applies it.
type PreparedSnapshot struct {
	state                State
	path                 []entry
	stateData, statsData json.RawMessage
	hasEntries           bool
	preview              *previewMetadata
}

// LiveSettings reads only fields explicitly supplied by get_state, never
// inherited metadata from the previous projection or a disk preview.
func (p *PreparedSnapshot) LiveSettings() (provider, model, thinking string, ok bool) {
	provider, model, level := p.LiveFields()
	if model == "" || level == nil {
		return "", "", "", false
	}
	return provider, model, *level, true
}

// LiveFields is LiveSettings for one field at a time: an empty model or a
// nil level means this get_state did not report it.
func (p *PreparedSnapshot) LiveFields() (provider, model string, thinking *string) {
	var v struct {
		Model         struct{ Provider, ID string }
		ThinkingLevel *string
	}
	if json.Unmarshal(p.stateData, &v) != nil {
		return
	}
	return v.Model.Provider, v.Model.ID, v.ThinkingLevel
}

func (p *PreparedSnapshot) HasEntries() bool { return p.hasEntries }

// HistoryIncomplete distinguishes a missing or truncated history from a
// complete one with no declarations or an exhausted replay budget.
func (p *PreparedSnapshot) HistoryIncomplete() bool {
	return !p.hasEntries || p.state.entriesCache.gap
}

func (s historyState) clone() historyState {
	s.records = slices.Clone(s.records)
	s.live = slices.Clone(s.live)
	s.tools = maps.Clone(s.tools)
	s.toolIDs = slices.Clone(s.toolIDs)
	s.aliases = maps.Clone(s.aliases)
	s.pathIDs = maps.Clone(s.pathIDs)
	return s
}

func detachedState(s State) State {
	s.historyState = s.historyState.clone()
	s.metadataChanges = maps.Clone(s.metadataChanges)
	s.Items = slices.Clone(s.Items)
	s.Steering = slices.Clone(s.Steering)
	s.FollowUp = slices.Clone(s.FollowUp)
	s.projection = nil
	return s
}

// Detached captures an independent state for ordered background replay. Call it
// on the owner's goroutine. Native record versions are immutable; mutable
// containers are copied. No extension capability is retained: the recipient
// must attach its own independently owned projection before replaying events.
// Treat exported item payloads as read-only, just as with the original State.
func (s *State) Detached() State { return detachedState(*s) }

func (s *State) SnapshotPreparation() SnapshotPreparation {
	return SnapshotPreparation{base: detachedState(*s)}
}

// Prepare parses, reconciles aliases/live records, hashes message content and
// constructs record-local presentation off the event loop. The caller must
// validate the captured owner/backend/revision before applying the result.
// A stats error can accompany a valid result; an invalid state/history cannot.
func (p SnapshotPreparation) Prepare(state, entries, stats json.RawMessage) (*PreparedSnapshot, error) {
	next := p.base
	out := &PreparedSnapshot{hasEntries: len(entries) > 0, stateData: slices.Clone(state), statsData: slices.Clone(stats)}
	if len(state) > 0 {
		if err := next.LoadState(state); err != nil {
			return nil, err
		}
	}
	if out.hasEntries {
		parsed, err := next.parsedSnapshot(entries)
		if err != nil {
			return nil, err
		}
		out.path = parsed.path
		next.loadParsedEntries(parsed)
	}
	var err error
	if len(stats) > 0 {
		err = next.LoadStats(stats)
	}
	out.state = next
	return out, err
}

// PrepareFile prepares a read-only native history preview without encoding and
// reparsing a get_entries envelope. It provides no backend/queue authority;
// callers must still validate the captured owner and revision before applying.
func (p SnapshotPreparation) PrepareFile(path string) (Header, *PreparedSnapshot, error) {
	header, history, err := readPreviewHistory(path)
	if err != nil {
		return header, nil, err
	}
	// Let branch decoding supply the preview fields without a second pass
	// over active message bodies. Other branches need only the cheap summary.
	entries := history.entries
	for i := range entries {
		if entries[i].Type == "message" {
			entries[i].preview = &previewMessage{}
		}
	}
	next := p.base
	parsed, err := next.snapshotFromEntries(entries, history.leaf, true)
	if err != nil {
		return header, nil, err
	}
	parsed.gap = history.incomplete
	if history.incomplete || (next.ID != "" && next.ID != header.ID) || (next.File != "" && next.File != path) {
		parsed.disableReplay()
	}
	out := &PreparedSnapshot{hasEntries: true, path: parsed.path, preview: preparePreviewMetadata(entries, parsed)}
	next.loadParsedEntries(parsed)
	out.state = next
	return header, out, nil
}

// ApplySnapshot performs only capability-owned metadata replay and container
// adoption. Record bodies and their projections have already been prepared.
// Extension capabilities stay on the event loop, never in the async result.
func (s *State) ApplySnapshot(p *PreparedSnapshot) {
	if p == nil {
		return
	}
	// Adopt only history fields from the captured state. Small metadata is
	// applied to the current owner, preserving fields omitted by endpoints
	// (for example a queue cleared while the history command was running).
	next := *s
	if len(p.stateData) > 0 {
		_ = next.LoadState(p.stateData) // Validated during preparation.
	}
	if len(p.statsData) > 0 {
		_ = next.LoadStats(p.statsData)
	}
	if p.preview != nil {
		// Only PrepareFile supplies historical metadata. RPC snapshots retain
		// get_state/get_session_stats authority, even with older model entries.
		next.Model, next.Thinking, next.Stats = p.preview.model, p.preview.thinking, p.preview.stats
		if tokens := next.Stats.ContextTokens; tokens != nil {
			next.Stats.ContextTokens = new(*tokens)
		}
	}
	if p.hasEntries {
		next.historyState = p.state.historyState.clone()
		for _, e := range p.path {
			if e.Type == "session_info" {
				next.Name = p.state.Name
				break
			}
		}
		next.replayExtensions(p.path)
		next.project()
	}
	*s = next
}
