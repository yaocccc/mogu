package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

// SnapshotPreparation owns detached containers and immutable record versions.
// Capturing it must happen on the State's owning goroutine.
type SnapshotPreparation struct {
	base    State
	Request shared.SnapshotPreparation
}

// PreparedSnapshot is a single snapshot result, not a cache. Its internals are
// private so callers cannot mutate records while another goroutine applies it.
type PreparedSnapshot struct {
	state           State
	path            []entry
	stateData       *stateFields
	statsData       json.RawMessage
	provider, model string
	thinking        *string
	activity        NativeActivity
	hasEntries      bool
	preview         *previewMetadata
}

// LiveSettings reads only fields explicitly supplied by get_state, never
// inherited metadata from the previous projection or a disk preview.
func (p *PreparedSnapshot) LiveSettings() (provider, model, thinking string, ok bool) {
	if p.model == "" || p.thinking == nil {
		return "", "", "", false
	}
	return p.provider, p.model, *p.thinking, true
}

type uniqueField[T any] struct {
	value T
	set   bool
}

func (v *uniqueField[T]) UnmarshalJSON(raw []byte) error {
	if v.set {
		return errors.New("duplicate JSON field")
	}
	v.set = true
	return json.Unmarshal(raw, &v.value)
}

// NativeActivity requires explicit get_state evidence for every dispatch.
// Optional native input lists can veto idle, but their contents are never kept.
type NativeActivity struct {
	IsStreaming, IsCompacting uniqueField[*bool]
	PendingMessageCount       uniqueField[*int]
	Steering, FollowUp        uniqueField[pendingInput]
}

type pendingInput bool

func (p *pendingInput) UnmarshalJSON(raw []byte) error {
	if len(raw) < 2 || raw[0] != '[' {
		return errors.New("invalid Pi pending input")
	}
	*p = len(bytes.TrimSpace(raw[1:len(raw)-1])) != 0
	return nil
}

func (a NativeActivity) Valid() bool {
	return a.IsStreaming.value != nil && a.IsCompacting.value != nil &&
		a.PendingMessageCount.value != nil && *a.PendingMessageCount.value >= 0
}

func (a NativeActivity) Idle() bool {
	return a.Valid() && !*a.IsStreaming.value && !*a.IsCompacting.value &&
		*a.PendingMessageCount.value == 0 && !bool(a.Steering.value || a.FollowUp.value)
}

func (p *PreparedSnapshot) Activity() NativeActivity { return p.activity }

func (p *PreparedSnapshot) readEvidence(raw json.RawMessage) {
	if json.Unmarshal(raw, &p.activity) != nil {
		p.activity = NativeActivity{}
	}
	var v struct {
		Model uniqueField[struct {
			Provider, ID uniqueField[string]
		}]
		ThinkingLevel uniqueField[*string]
	}
	if json.Unmarshal(raw, &v) == nil {
		p.provider, p.model, p.thinking = v.Model.value.Provider.value, v.Model.value.ID.value, v.ThinkingLevel.value
	}
}

func (p *PreparedSnapshot) HasEntries() bool { return p.hasEntries }

func (s historyState) clone() historyState {
	s.streamText, s.tailBase = nil, nil
	s.records = slices.Clone(s.records)
	s.live = slices.Clone(s.live)
	s.tools = maps.Clone(s.tools)
	s.stoppedTools = maps.Clone(s.stoppedTools)
	s.toolIDs = slices.Clone(s.toolIDs)
	s.aliases = maps.Clone(s.aliases)
	s.pathIDs = maps.Clone(s.pathIDs)
	return s
}

func detachedState(s State) State {
	s.historyState = s.historyState.clone()
	s.Items = slices.Clone(s.Items)
	return s
}

func (s *State) SnapshotPreparation() SnapshotPreparation {
	return SnapshotPreparation{base: detachedState(*s)}
}

// Prepare parses, reconciles aliases/live records, hashes message content and
// constructs record-local presentation off the event loop. The caller must
// validate the captured owner/backend/revision before applying the result.
// A stats error can accompany a valid result; an invalid state/history cannot.
func (p SnapshotPreparation) Prepare(state, entries, stats json.RawMessage) (*PreparedSnapshot, error) {
	next := p.base
	out := &PreparedSnapshot{hasEntries: len(entries) > 0, statsData: slices.Clone(stats)}
	if len(state) > 0 {
		out.stateData = new(stateFields)
		if err := json.Unmarshal(state, out.stateData); err != nil {
			return nil, err
		}
		next.applyState(*out.stateData)
		out.readEvidence(state)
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
// reparsing a get_entries envelope. It provides no backend authority;
// callers must still validate the captured owner and revision before applying.
func (p SnapshotPreparation) PrepareFile(path string) (Header, *PreparedSnapshot, error) {
	header, history, err := readPreviewHistory(path)
	if err != nil {
		return header, nil, err
	}
	// Let branch decoding supply the preview fields without a second pass
	// over active message bodies. Other branches need only the cheap summary.
	entries := history.entries
	msgCount := 0
	for i := range entries {
		if entries[i].Type == "message" {
			msgCount++
		}
	}
	if msgCount > 0 {
		previews := make([]previewMessage, msgCount)
		j := 0
		for i := range entries {
			if entries[i].Type == "message" {
				entries[i].preview = &previews[j]
				j++
			}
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

// ApplySnapshot adopts prepared history and refreshes owner metadata.
func (s *State) ApplySnapshot(p *PreparedSnapshot) {
	if p == nil {
		return
	}
	// Adopt only history fields from the captured state. Small metadata is
	// applied to the current owner, preserving fields omitted by endpoints.
	next := *s
	if p.stateData != nil {
		next.applyState(*p.stateData)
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
		next.project()
	}
	*s = next
}
