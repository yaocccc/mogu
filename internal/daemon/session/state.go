package session

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/native"
	"github.com/yaocccc/mogu/internal/maputil"
)

type content = native.Block

// Keep valid native diagnostics in the message key, never in public items.
// A malformed optional field must not discard the rest of a message or branch.
type diagnosticBody string

func (d *diagnosticBody) UnmarshalJSON(raw []byte) error {
	var text string
	_ = json.Unmarshal(raw, &text)
	*d = diagnosticBody(text)
	return nil
}

type message struct {
	Role                     string          `json:"role"`
	CustomType               string          `json:"customType,omitempty"`
	Content                  json.RawMessage `json:"content"`
	Details                  json.RawMessage `json:"details,omitempty"`
	partial                  bool
	Timestamp                json.RawMessage `json:"timestamp"`
	ToolCallID               string          `json:"toolCallId"`
	ParentToolCallID         string          `json:"parentToolCallId,omitempty"`
	ToolName                 string          `json:"toolName"`
	IsError                  *bool           `json:"isError,omitempty"`
	ErrorMessage             diagnosticBody  `json:"errorMessage"`
	StopReason               string          `json:"stopReason"`
	Command, Output, Summary string
	ExitCode                 *int  `json:"exitCode"`
	Display                  *bool `json:"display"`
	// stream is the authoritative content while applying deltas. Its slice and
	// blocks are immutable after publication; the next delta replaces them.
	// Content is nil in this mode, not a second serialized copy of the body.
	stream []content
}
type record struct {
	id, key string
	// Keep backend identity separate from the stable display alias.
	entryID string
	msg     message
	summary string
	// Owned by this record version; replaced together with msg or summary.
	projection *recordProjection
	compaction *CompactionMetrics
}
type entry struct {
	Fields        *native.Fields `json:"-"`
	Type, ID      string
	ParentID      *string `json:"parentId"`
	Message       json.RawMessage
	preview       *previewMessage // cold files only; dropped before caching the path
	Summary, Name string
	CustomType    string
	Data          json.RawMessage
	// Tool ownership is independent of the native parentId branch link.
	ParentToolCallID string `json:"parentToolCallId,omitempty"`
	// Optional preview metadata stays raw so invalid metadata cannot prevent
	// otherwise readable history from being rendered.
	Provider      json.RawMessage `json:"provider,omitempty"`
	ModelID       json.RawMessage `json:"modelId,omitempty"`
	ThinkingLevel json.RawMessage `json:"thinkingLevel,omitempty"`
	Usage         json.RawMessage `json:"usage,omitempty"`
}

// inheritOwner reports whether the envelope changed the decoded message key.
func (m *message) inheritOwner(owner string) bool {
	if owner == "" || m.ParentToolCallID != "" {
		return false
	}
	m.ParentToolCallID = owner
	return true
}

func (m message) topLevelUser() bool {
	return m.Role == "user" && m.ParentToolCallID == ""
}

func (m message) topLevelResult() bool {
	return m.Role == "toolResult" && m.ParentToolCallID == ""
}

func keyOf(m message) string { return m.key(m.contentBlocks()) }

// Hash the encoder's output directly, without copying a potentially large
// tool result or image into a second buffer. Compact JSON contains no literal
// line feeds, so dropping the encoder's final LF preserves the Marshal key.
type keyHash struct{ hash.Hash }

func (h keyHash) Write(p []byte) (int, error) {
	h.Hash.Write(bytes.TrimSuffix(p, []byte{'\n'}))
	return len(p), nil
}

func (m message) key(parts []content) string {
	// Several queued messages can share Date.now(). Include canonical content,
	// not just the timestamp, so distinct messages never overwrite each other.
	// Encode the canonical blocks directly in the original wire-field order.
	h := keyHash{sha256.New()}
	enc := json.NewEncoder(h)
	err := enc.Encode(struct {
		Role       string    `json:"role"`
		CustomType string    `json:"customType,omitempty"`
		Content    []content `json:"content"`
		messageJSON
	}{m.Role, m.CustomType, parts, messageJSON(m)})
	if err != nil {
		// A partial block may contain invalid raw arguments. The original
		// two-step encoder then hashed a null content field, not an empty key.
		m.Content, _ = json.Marshal(parts)
		h.Reset()
		_ = enc.Encode(messageJSON(m))
	}
	var digest [sha256.Size * 2]byte
	hex.Encode(digest[:], h.Sum(nil))
	return m.Role + ":" + string(digest[:])
}
func blocks(raw json.RawMessage) []content {
	parts, _ := parseBlocks(raw)
	return parts
}
func parseBlocks(raw json.RawMessage) ([]content, error) {
	// Structured content is the common case. Trying the legacy string shape
	// first validates and walks the entire array just to get a type error.
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && (trimmed[0] == '"' || trimmed[0] == 'n') {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return []content{{Type: "text", Text: text}}, nil
		}
	}
	var out []content
	err := json.Unmarshal(raw, &out)
	return out, err
}

func blockText(content []content) string {
	if len(content) == 1 && content[0].Type == "text" {
		return content[0].Text
	}
	var b strings.Builder
	for _, c := range content {
		text := c.Text
		if c.Type == "image" {
			text = "[image]"
		} else if c.Type != "text" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
	}
	return b.String()
}
func (s *State) init() {
	if s.tools == nil {
		s.tools = map[string]toolState{}
	}
	if s.aliases == nil {
		s.aliases = map[string]string{}
	}
}

// WriterStopped clears activity owned by the departed process. A replacement
// may only supply metadata, leaving this State's visible history in place.
func (s *State) WriterStopped() {
	s.endRun(false)
	s.Steering, s.FollowUp = nil, nil
}

func (s *State) endRun(dirty bool) {
	// Settle the pending batch before another run can start in the same batch.
	// Only a freshly projected slice is private to this call.
	if dirty {
		s.project()
	}
	private := dirty
	for i := range s.Items {
		it := &s.Items[i]
		if it.Role == "tool" && (it.Running || !it.HasResult) {
			// Calls and partial messages may have no execution overlay. Remember
			// their run boundary without making the result final or forkable.
			maputil.Put(&s.stoppedTools, it.ToolID, true)
		}
		if it.Running {
			if !private {
				s.Items = slices.Clone(s.Items)
				private = true
			}
			s.Items[i].Running = false
		}
	}
	for id, t := range s.tools {
		if t.Running {
			t.Running = false
			s.tools[id] = t
		}
	}
	s.runActive, s.Busy, s.Compacting = false, false, false
	s.active = ""
	s.tailBase, s.tailBusy, s.tailFiltered = nil, false, false
	s.tailTool = toolFields{}
	s.streamText = nil
}

func (s *State) LoadState(raw json.RawMessage) error {
	var v struct {
		SessionID, SessionFile, SessionName, Cwd, ThinkingLevel string
		Model                                                   ModelInfo
		IsStreaming, IsCompacting                               bool
		Steering, FollowUp                                      []string
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if s.loadedState && v.SessionID != "" && s.ID != "" && s.ID != v.SessionID {
		s.historyState = historyState{serial: s.serial}
		s.runActive = false
		s.Items = nil
		s.MessageCount = 0
	}
	if s.ID != v.SessionID || s.File != v.SessionFile {
		s.entriesCache = nil
	}
	s.ID = v.SessionID
	s.File = v.SessionFile
	s.Name = v.SessionName
	s.Cwd = cmp.Or(v.Cwd, s.Cwd)
	s.Model = v.Model
	s.Thinking = v.ThinkingLevel
	// A get_state response can race agent_start; only settled ends an observed run.
	s.runActive = s.runActive || v.IsStreaming
	s.Busy = s.runActive
	s.Compacting = v.IsCompacting
	s.loadedState = true
	if v.Steering != nil {
		s.Steering = v.Steering
	}
	if v.FollowUp != nil {
		s.FollowUp = v.FollowUp
	}
	return nil
}
func (s *State) LoadStats(raw json.RawMessage) error {
	var v struct {
		UserMessages, AssistantMessages       int
		ToolResults, ToolCalls, TotalMessages int
		Tokens                                struct{ Input, Output, CacheRead, CacheWrite, Total, TotalTokens int }
		Cost                                  *float64
		ContextUsage                          *struct {
			Tokens        *int
			Percent       *float64
			ContextWindow int
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	s.Stats = Stats{
		Input: v.Tokens.Input, Output: v.Tokens.Output, CacheRead: v.Tokens.CacheRead, CacheWrite: v.Tokens.CacheWrite, Total: v.Tokens.Total, ContextWindow: s.Model.ContextWindow,
		UserMessages: v.UserMessages, AssistantMessages: v.AssistantMessages, ToolResults: v.ToolResults, ToolCalls: v.ToolCalls, TotalMessages: v.TotalMessages,
	}
	s.Stats.Total = cmp.Or(s.Stats.Total, v.Tokens.TotalTokens, s.Stats.Input+s.Stats.Output+s.Stats.CacheRead+s.Stats.CacheWrite)
	if v.Cost != nil {
		s.Stats.Cost = *v.Cost
		s.Stats.HasCost = true
	}
	if v.ContextUsage != nil {
		s.Stats.ContextTokens = v.ContextUsage.Tokens
		s.Stats.ContextPercent = v.ContextUsage.Percent
		s.Stats.ContextWindow = v.ContextUsage.ContextWindow
	}
	return nil
}

func (s *State) LoadEntries(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil // Absent history leaves the current snapshot intact.
	}
	parsed, err := s.parsedSnapshot(raw)
	if err != nil {
		return err
	}
	// Parsing is the only fallible step. A synchronous load can reconcile
	// directly with this owner's projection, without a detached round trip.
	s.loadParsedEntries(parsed)
	return nil
}

// Reconcile a parsed snapshot with a detached preparation or the live
// owner. Extension capabilities are available only on the owner.
func (s *State) loadParsedEntries(parsed *snapshotCache) {
	leaf, path, seen := parsed.leaf, parsed.path, parsed.pathIDs
	branchChanged := s.leaf != "" && leaf != s.leaf && !seen[s.leaf]
	// Only pending messages need content aliases. Persisted messages
	// keep their display IDs through their native entries, even on forks.
	s.aliases = make(map[string]string)
	s.init()
	priorDetails := map[string]json.RawMessage{}
	if branchChanged {
		s.streamText = nil
		s.live = nil
		s.tools = map[string]toolState{}
		s.toolIDs = nil
		s.stoppedTools = nil
		s.active = ""
	} else {
		s.live = slices.Clone(s.live)
		s.stoppedTools = maps.Clone(s.stoppedTools)
		// Deltas mutate the live message after its initial key was recorded.
		// Compare the current snapshot when a refresh races message_end.
		for i := range s.live {
			r := &s.live[i]
			if r.msg.stream != nil || r.key == "" {
				r.key = keyOf(r.msg)
			}
			s.aliases[r.key] = cmp.Or(s.aliases[r.key], r.id)
		}
		for _, records := range [][]record{s.records, s.live} {
			for _, r := range records {
				if r.msg.topLevelResult() && len(r.msg.Details) > 0 {
					priorDetails[r.msg.ToolCallID] = r.msg.Details
				}
			}
		}
		for id, t := range s.tools {
			if len(t.Details) != 0 && len(priorDetails[id]) == 0 {
				priorDetails[id] = t.Details
			}
		}
	}
	next := slices.Grow([]record(nil), len(parsed.messages))
	var persistedTools map[string]bool
	usedAliases := map[string]bool{}
	// An unchanged prefix already has the right order. Only an actual
	// move (or a projected subrange) needs a second index of the records.
	var previousRecords map[string]*record
	previousAt := func(i int, id string) *record {
		if i < len(s.records) && s.records[i].entryID == id {
			return &s.records[i]
		}
		if len(s.records) == 0 || s.pathIDs != nil && !s.pathIDs[id] {
			return nil
		}
		if previousRecords == nil {
			previousRecords = make(map[string]*record, len(s.records))
			for i := range s.records {
				previousRecords[s.records[i].entryID] = &s.records[i]
			}
		}
		return previousRecords[id]
	}
	for _, e := range slices.Backward(path) {
		switch e.Type {
		case "message":
			cached := parsed.messages[e.ID]
			m, k := cached.message, cached.key
			// The cache keys only the inner message. An envelope-only owner
			// must not reuse an untagged projection or its live alias.
			if m.inheritOwner(e.ParentToolCallID) {
				k = keyOf(m)
			}
			if m.topLevelResult() {
				delete(s.stoppedTools, m.ToolCallID)
				maputil.Put(&persistedTools, m.ToolCallID, true)
				if len(m.Details) == 0 && len(priorDetails[m.ToolCallID]) > 0 {
					m.Details = priorDetails[m.ToolCallID]
					k = keyOf(m) // Fallback details belong to this reconciliation only.
				}
			}
			previous := previousAt(len(next), e.ID)
			id := s.aliases[k]
			delete(s.aliases, k)
			if previous != nil && previous.id != "" {
				id = previous.id
			}
			// Reserve all native IDs before assigning a single alias. An
			// earlier message must not take a later entry's fallback ID.
			if id == "" || seen[id] || usedAliases[id] {
				id = e.ID
			} else {
				usedAliases[id] = true
			}
			r := record{id: id, entryID: e.ID, key: k, msg: m}
			if id == e.ID && k == cached.key {
				r.projection = cached.projection
			}
			if r.projection == nil && previous != nil && previous.id == id && previous.key == k {
				r.projection = previous.projection
			}
			next = append(next, r)
		case "compaction":
			next = append(next, record{id: e.ID, summary: "Context compacted — earlier messages retained\n" + e.Summary})
		case "branch_summary":
			next = append(next, record{id: e.ID, summary: "Branch summary\n" + e.Summary})
		case "session_info":
			s.Name = e.Name
		}
	}
	s.pathIDs = maps.Clone(seen)
	var remaining []record
	for _, r := range s.live {
		if r.msg.topLevelResult() && persistedTools[r.msg.ToolCallID] {
			delete(s.aliases, r.key)
		}
		if s.aliases[r.key] == "" {
			continue
		}
		if seen[r.id] || usedAliases[r.id] {
			id := s.nextLiveID("live")
			if s.active == r.id {
				s.active = id
			}
			r.id, r.projection, s.aliases[r.key] = id, nil, id
		}
		remaining = append(remaining, r)
	}
	s.live = remaining
	s.records, s.persistedTools = next, persistedTools
	s.leaf = leaf
	s.entriesCache = parsed
	s.replayExtensions(path)
	s.project()
}

// LoadMessages is only a compatibility fallback. Once full entries are loaded,
// a compacted get_messages response must never erase that history.
func (s *State) LoadMessages(raw json.RawMessage) error {
	var v struct{ Messages []message }
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	s.init()
	known := map[string]bool{}
	for _, records := range [][]record{s.records, s.live} {
		for _, r := range records {
			known[r.key] = true
		}
	}
	for _, m := range v.Messages {
		parts := m.contentBlocks()
		if k := m.key(parts); !known[k] {
			s.appendLive("message", k, m).projectBlocks(parts)
			known[k] = true
		}
	}
	s.project()
	return nil
}
func (s *State) nextLiveID(prefix string) string {
	for {
		s.serial++
		id := prefix + "-" + strconv.FormatUint(s.serial, 10)
		if !s.pathIDs[id] {
			return id
		}
	}
}

func (s *State) appendLive(prefix, key string, m message) *record {
	id := s.nextLiveID(prefix)
	if key != "" {
		s.aliases[key] = id
	}
	s.live = append(s.live, record{id: id, key: key, msg: m})
	return &s.live[len(s.live)-1]
}

type assistantUpdate struct {
	Type                         string
	ContentIndex                 int
	Delta, Content, ID, ToolName string
	ToolCall                     json.RawMessage
	Message, Error               json.RawMessage
}

func (u assistantUpdate) validIndex() bool { return u.ContentIndex >= 0 && u.ContentIndex <= 100000 }
func (u assistantUpdate) delta() bool {
	return u.Type == "text_delta" || u.Type == "thinking_delta" || u.Type == "toolcall_delta"
}

type event struct {
	Type, ToolName, ToolCallID string
	Result                     json.RawMessage
	IsError                    *bool
	Message, TurnIndex         json.RawMessage
	AssistantMessageEvent      assistantUpdate
	ParentToolCallID           string
	Args, PartialResult        json.RawMessage
	Steering, FollowUp         []string
	Name, Level                string
	decoded                    *liveResult
	raw                        json.RawMessage
}

// LiveEvent lets the actor classify an event and feed both projections with
// one decode. The typed results shadow the raw fields used by replay.
type LiveEvent struct {
	event
	Aborted               bool
	PartialResult, Result *liveResult
}

type liveResult struct {
	toolResult
	ToolCallID string
}

func (e *LiveEvent) result() *liveResult {
	if e.Type == "tool_execution_end" {
		return e.Result
	}
	return e.PartialResult
}

func (e *LiveEvent) ToolDetails() json.RawMessage {
	if r := e.result(); r != nil {
		return r.Details
	}
	return nil
}

// A record that fails joint decoding may still be valid for an individual
// consumer. In that case Decoded is nil and each uses its original schema.
type ActorRecord struct {
	Raw     json.RawMessage
	Decoded *LiveEvent
}

func (u assistantUpdate) final() (json.RawMessage, bool) {
	if u.Type == "error" {
		return u.Error, true
	}
	return u.Message, u.Type == "done"
}

// Batch-local state never escapes to a checkpoint or another projector.
type eventBatch struct {
	*State
	dirty, refresh bool
}

func (s *State) Apply(raw json.RawMessage) bool {
	return s.ApplyBatch([]json.RawMessage{raw})
}

// ApplyBatch observes every event in order, but only projects the final state.
// Adjacent deltas for the same block can share one immutable replacement. A
// snapshot, even one accompanying a delta, remains authoritative.
func (s *State) ApplyBatch(events []json.RawMessage) bool {
	refresh, _ := s.ApplyLiveBatch(events, nil, time.Time{})
	return refresh
}

// ApplyLiveBatch feeds both projections in native order. Usage sees each
// individual delta before transcript coalescing, including worker results.
// The returned prefix belongs to the pre-batch Items and is unchanged in
// the new projection. A full projection makes no such guarantee.
func (s *State) ApplyLiveBatch(events []json.RawMessage, working *WorkingState, now time.Time) (refresh bool, unchanged []Item) {
	refresh, change := s.ApplyActorBatch(events, working, now, nil)
	return refresh, change.Unchanged
}

// ItemChange describes a proven unchanged prefix or an append-only delta.
// An in-place replacement also saves the previous item for the actor's diff.
type ItemChange struct {
	Unchanged      []Item
	Previous       *Item
	Text, Thinking string
}

// ApplyActorBatch may update the last item in owned, the actor's private
// current projection with a fixed visibility policy. Pass nil if any reader
// retains this slice or if the visibility policy can change between events.
func (s *State) ApplyActorBatch(events []json.RawMessage, working *WorkingState, now time.Time, owned []Item) (refresh bool, change ItemChange) {
	return s.applyBatch(len(events), func(i int) ActorRecord { return ActorRecord{Raw: events[i]} }, working, now, owned)
}

// ApplyActorRecords shares the ownership contract of ApplyActorBatch.
func (s *State) ApplyActorRecords(records []ActorRecord, working *WorkingState, now time.Time, owned []Item) (bool, ItemChange) {
	return s.applyBatch(len(records), func(i int) ActorRecord { return records[i] }, working, now, owned)
}

func (s *State) applyBatch(count int, recordAt func(int) ActorRecord, working *WorkingState, now time.Time, owned []Item) (refresh bool, change ItemChange) {
	batch := eventBatch{State: s}
	var pending assistantUpdate
	var deltas strings.Builder
	pendingCount := 0
	flush := func() {
		if pending.Type != "" {
			if count > 1 {
				pending.Delta = deltas.String()
			}
			// Only a single run covering the entire batch can reuse its prefix.
			if pendingCount != count || !s.appendTailDelta(pending, owned, &change) {
				batch.updateBlock(pending)
			}
			pendingCount = 0
			deltas.Reset()
			pending = assistantUpdate{}
		}
	}
	tail := s.runningToolTail(owned)
	var e event
	for i := range count {
		record := recordAt(i)
		if live := record.Decoded; live != nil {
			e = live.event
			e.decoded, e.raw = live.result(), record.Raw
		} else {
			// Reuse only the envelope, never slices held by an earlier event.
			e = event{}
			if json.Unmarshal(record.Raw, &e) != nil {
				tail = nil
				if working != nil {
					working.Apply(record.Raw, now)
				}
				continue
			}
		}
		if working != nil {
			working.apply(e, now)
		}
		// Check the envelope before coalescing bare assistant deltas.
		if e.ParentToolCallID != "" && (e.Type == "message_start" || e.Type == "message_update" || e.Type == "message_end") {
			continue
		}
		if tail != nil && (e.Type != "tool_execution_update" || e.ParentToolCallID != "" || e.ToolCallID != tail.ToolID) {
			tail = nil
		}
		s.init()
		u := e.AssistantMessageEvent
		if e.Type == "message_update" && (len(e.Message) == 0 || string(e.Message) == "null") && u.delta() {
			if pending.Type != u.Type || pending.ContentIndex != u.ContentIndex {
				flush()
				pending = u
			}
			pendingCount++
			if count > 1 {
				deltas.WriteString(u.Delta)
			}
			continue
		}
		flush()
		batch.applyEvent(e)
	}
	flush()
	if batch.dirty {
		if tail != nil {
			change = s.updateToolTail(tail)
		} else {
			s.project()
		}
	}
	return batch.refresh, change
}

func (s *eventBatch) applyEvent(e event) {
	switch e.Type {
	case "agent_start":
		s.markMetadata("isStreaming")
		s.Busy = true
		s.runActive = true
	case "agent_end": // May be followed by retries or queue processing.
	case "agent_settled":
		s.markMetadata("isStreaming", "isCompacting")
		s.endRun(s.dirty)
		s.dirty = false
		s.refresh = true
	case "compaction_start", "compaction_end":
		s.markMetadata("isCompacting")
		s.Compacting = e.Type == "compaction_start"
		s.refresh = s.refresh || !s.Compacting
	case "queue_update":
		s.markMetadata("steering", "followUp")
		s.Steering = e.Steering
		s.FollowUp = e.FollowUp
	case "session_info_changed":
		s.markMetadata("sessionName")
		s.Name = e.Name
	case "thinking_level_changed":
		s.markMetadata("thinkingLevel")
		s.Thinking = e.Level
	case "entry_appended":
		s.refresh = true
	case "message_start", "message_end", "message_update":
		// Older Pi versions can supply a whole snapshot even on an update.
		if len(e.Message) > 0 && string(e.Message) != "null" {
			var m message
			if json.Unmarshal(e.Message, &m) == nil && (m.Role != "" || e.Type == "message_update") {
				m.partial = m.Role == "assistant" && e.Type != "message_end"
				s.upsert(m, e.Type == "message_end")
				break
			}
		}
		if e.Type != "message_update" {
			break
		}
		u := e.AssistantMessageEvent
		if r, final := u.final(); final {
			var m message
			if json.Unmarshal(r, &m) == nil && m.Role != "" {
				// This closes the current stream block, but a nested error
				// does not by itself end the assistant attempt.
				m.partial = m.Role == "assistant" && u.Type == "error"
				s.upsert(m, true)
			}
			break
		}
		s.updateBlock(u)
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		// Nested calls belong to their parent's result/details, not the
		// transcript. Caching them here leaves orphan tools at the end of
		// every subsequent turn because no top-level message references them.
		if e.ParentToolCallID != "" {
			break
		}
		t, exists := s.tools[e.ToolCallID]
		// A persisted result stays final after its live overlay is released.
		if e.Type != "tool_execution_end" && (exists && !t.Running || s.stoppedTools[e.ToolCallID] || s.persistedTools[e.ToolCallID]) {
			break
		}
		if !exists {
			s.toolIDs = append(s.toolIDs, e.ToolCallID)
		}
		t.ID = "tool:" + e.ToolCallID
		t.Role = "tool"
		t.ToolID = e.ToolCallID
		t.ToolName = cmp.Or(e.ToolName, t.ToolName)
		if len(e.Args) > 0 {
			t.Arguments = e.Args
			t.argumentCharsKnown = false
		}
		t.Running = e.Type != "tool_execution_end"
		t.final = !t.Running
		result := e.PartialResult
		if t.final {
			result = e.Result
			t.HasResult = true
		}
		if res := e.decoded; res != nil {
			t.setResult(res.toolResult)
		} else if len(result) > 0 && string(result) != "null" {
			var res toolResult
			if json.Unmarshal(result, &res) == nil {
				t.setResult(res)
			}
		}
		if e.IsError != nil {
			t.Error = *e.IsError
			t.errorKnown = true
		}
		t.estimate()
		s.tools[e.ToolCallID] = t
		s.dirty = true
	}
}

func (s *eventBatch) upsert(m message, finished bool) {
	if m.ParentToolCallID != "" {
		return
	}
	s.streamText = nil
	if m.Role == "toolResult" {
		if !finished && s.stoppedTools[m.ToolCallID] {
			return
		}
		m.partial = !finished
	}
	k := keyOf(m)
	for i := range s.live {
		r := &s.live[i]
		if r.key == k || (m.Role == "assistant" && r.id == s.active) || (m.Role == "toolResult" && r.msg.topLevelResult() && m.ToolCallID != "" && m.ToolCallID == r.msg.ToolCallID) {
			if m.Role == "toolResult" {
				if !r.msg.partial && !finished {
					return
				}
				if len(m.Details) == 0 {
					m.Details = r.msg.Details
				}
				if len(m.Content) == 0 {
					m.Content = r.msg.Content
				}
				m.IsError = cmp.Or(m.IsError, r.msg.IsError)
				k = keyOf(m)
			}
			if r.key != k {
				delete(s.aliases, r.key)
			}
			r.msg, r.key, r.projection = m, k, nil
			s.aliases[k] = r.id
			if finished && r.id == s.active {
				s.active = ""
			}
			s.dirty = true
			return
		}
	}
	for i := range s.records {
		r := &s.records[i]
		if r.key == k || (m.partial && m.ToolCallID != "" && r.msg.topLevelResult() && r.msg.ToolCallID == m.ToolCallID) {
			return
		}
	}
	r := s.appendLive("live", k, m)
	if m.Role == "assistant" && !finished {
		s.active = r.id
	}
	s.dirty = true
}

// A new snapshot or a different block can replace the prefix between batches.
// Builder.String shares the previous append's bytes, so the common equality
// check is constant time and no mutable buffer enters a record or checkpoint.
func (s *State) appendDelta(prefix, delta string) string {
	if s.streamText == nil || s.streamText.String() != prefix {
		s.streamText = new(strings.Builder)
		s.streamText.Grow(len(prefix) + len(delta))
		s.streamText.WriteString(prefix)
	}
	s.streamText.WriteString(delta)
	return s.streamText.String()
}

func (s *eventBatch) updateBlock(u assistantUpdate) {
	if !u.validIndex() {
		return
	}
	var r *record
	for i := len(s.live) - 1; i >= 0; i-- {
		if s.live[i].id == s.active {
			r = &s.live[i]
			break
		}
	}
	if r == nil {
		r = s.appendLive("live", "", message{Role: "assistant", stream: []content{}})
		s.active = r.id
	}
	b := r.msg.contentBlocks()
	// Checkpoints may still hold the streamed slice. Copy and grow in one step.
	if r.msg.stream != nil || u.ContentIndex >= len(b) {
		next := make([]content, max(len(b), u.ContentIndex+1))
		copy(next, b)
		b = next
	}
	c := &b[u.ContentIndex]
	if !u.delta() {
		s.streamText = nil
	}
	switch u.Type {
	case "text_start":
		c.Type = "text"
	case "text_delta":
		c.Type, c.Text = "text", s.appendDelta(c.Text, u.Delta)
	case "text_end":
		c.Type, c.Text = "text", u.Content
	case "thinking_start":
		c.Type = "thinking"
	case "thinking_delta":
		c.Type, c.Thinking = "thinking", s.appendDelta(c.Thinking, u.Delta)
	case "thinking_end":
		c.Type, c.Thinking = "thinking", u.Content
	case "toolcall_start":
		c.Type = "toolCall"
		c.ID = u.ID
		c.Name = u.ToolName
	case "toolcall_delta":
		c.Type = "toolCall"
		c.Data = s.appendDelta(c.Data, u.Delta)
	case "toolcall_end":
		var final content
		if json.Unmarshal(u.ToolCall, &final) == nil {
			*c = final
		}
	}
	for i := range b {
		if b[i].Arguments == nil {
			// The previous JSON round-trip materialized absent raw
			// arguments as null; preserve that projection distinction.
			b[i].Arguments = json.RawMessage("null")
		}
	}
	r.msg.Content, r.msg.stream = nil, b
	r.projection = nil
	s.dirty = true
}

// A preparation may be reused concurrently. Build new containers only when
// something is released, keeping the arrival order of unbound executions.
func (s *State) releaseTools(covered func(string) bool) {
	first := slices.IndexFunc(s.toolIDs, covered)
	if first < 0 {
		return
	}
	kept := slices.Clone(s.toolIDs[:first])
	for _, id := range s.toolIDs[first+1:] {
		if !covered(id) {
			kept = append(kept, id)
		}
	}
	tools := make(map[string]toolState, len(kept))
	for _, id := range kept {
		tools[id] = s.tools[id]
	}
	s.tools, s.toolIDs = tools, kept
}

func (s *State) project() {
	// Reserve one item per record on initial load. Live tools may arrive
	// before their records, but a branch change must not pin the old capacity.
	n := len(s.records) + len(s.live)
	items := make([]Item, 0, min(max(len(s.Items)+1, n), n+len(s.toolIDs)))
	messageIndex := 0
	filtered := false
	type slot struct {
		index  int
		fields toolFields
	}
	toolIndex := map[string]slot{}
	appendTool := func(t toolState) {
		at, found := toolIndex[t.ToolID]
		if found {
			t = mergeTool(t, toolState{items[at.index], at.fields})
			items[at.index] = t.Item
		} else {
			at.index = len(items)
			items = append(items, t.Item)
		}
		toolIndex[t.ToolID] = slot{at.index, t.toolFields}
	}
	appendRecords := func(records []record) {
		for i := range records {
			r := &records[i]
			p := r.project()
			if !p.visible {
				continue
			}
			messageIndex++
			// Optional visibility does not change native ordinals or caches.
			if r.summary == "" && s.projection != nil && s.projection.HideMessage(r.msg.Role, r.msg.CustomType) {
				filtered = true
				continue
			}
			for _, block := range p.blocks {
				t := block.item
				t.MessageIndex = messageIndex
				if block.busy {
					t.Running = s.Busy
				} else if block.active {
					t.Running = r.id == s.active
				}
				if block.tool {
					appendTool(toolState{t, block.fields})
				} else {
					items = append(items, t)
				}
			}
		}
	}
	appendRecords(s.records)
	// Only the native prefix proves coverage. A live message_end can
	// still be replaced by a less complete persisted result.
	if len(toolIndex) > 0 && len(s.toolIDs) > 0 {
		s.releaseTools(func(id string) bool {
			at, ok := toolIndex[id]
			return ok && (toolState{items[at.index], at.fields}).covers(s.tools[id])
		})
	}
	appendRecords(s.live)
	s.tailTool = toolFields{}
	// Overlay authoritative live tool output without losing persisted arguments.
	for id, at := range toolIndex {
		t := toolState{items[at.index], at.fields}
		if live, ok := s.tools[id]; ok {
			// A completed history result wins over older execution events,
			// but may omit details known only to the live overlay.
			ordinal := t.MessageIndex
			if t.final {
				t = mergeTool(t, live)
			} else {
				t = mergeTool(live, t)
			}
			t.MessageIndex = ordinal
		}
		if t.Running && s.stoppedTools[id] {
			t.Running = false
		}
		t.estimate()
		items[at.index] = t.Item
		if at.index == len(items)-1 && t.Running {
			s.tailTool = t.toolFields
		}
	}
	// A start may precede the assistant snapshot. Preserve arrival order.
	for _, id := range s.toolIDs {
		if _, ok := toolIndex[id]; !ok {
			items = append(items, s.tools[id].Item)
		}
	}
	if len(items) == 0 {
		items = nil
	}
	s.Items = items
	s.MessageCount = messageIndex
	s.tailBase, s.tailBusy, s.tailFiltered = nil, false, filtered
	if len(items) != 0 && (s.active != "" || items[len(items)-1].Running) {
		s.tailBase, s.tailBusy = &items[0], s.Busy
	}
}

// messageJSON retains the wire fields without recursively calling MarshalJSON.
// Decoded snapshots continue to own their untouched raw Content; streamed
// messages instead own immutable structured blocks until a snapshot replaces
// them. Both representations have the same serialization and content key.
type messageJSON message

func (m message) MarshalJSON() ([]byte, error) {
	wire := messageJSON(m)
	if m.stream != nil {
		var err error
		wire.Content, err = json.Marshal(m.stream)
		if err != nil {
			return nil, err
		}
	}
	return json.Marshal(wire)
}

// Same backing storage proves the immutable streamed content version is still
// the same. A record's canonical key is not recomputed for every delta.
func (m message) sameStreamVersion(other message) bool {
	return (m.stream == nil) == (other.stream == nil) && len(m.stream) == len(other.stream) &&
		(len(m.stream) == 0 || &m.stream[0] == &other.stream[0])
}

// contentBlocks returns a read-only view. A delta must copy a streamed slice
// before replacing a block, including when it only appends to a string field.
// Raw snapshots are decoded on their first delta, not on every update.
func (m message) contentBlocks() []content {
	if m.stream != nil {
		return m.stream
	}
	return blocks(m.Content)
}

// DisplayName is presentation-only; it never renames the saved session.
func DisplayName(state State) string {
	if strings.TrimSpace(state.Name) != "" {
		return state.Name
	}
	for _, item := range state.Items {
		if item.Role == "user" && strings.TrimSpace(item.Text) != "" {
			return item.Text
		}
	}
	return ""
}
