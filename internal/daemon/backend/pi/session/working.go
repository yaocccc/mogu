package session

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/view"
)

const (
	workingDedupLimit = 4096
	workingPartLimit  = 4096
)

type workingUsage struct{ Input, Output float64 }
type workingFinished struct {
	usage    workingUsage
	identity [32]byte
}
type workingPart struct {
	kind                            string
	text, thinking, arguments, name int
}
type workingMessage struct {
	Role, ID         string
	ParentToolCallID string
	Timestamp        json.RawMessage
	Content          json.RawMessage
	Usage            *struct{ Input, Output, CacheRead, CacheWrite float64 }
}

// WorkingUsageObserver accounts for optional tool results in the current run.
type WorkingUsageObserver interface {
	Apply(json.RawMessage, string)
	Totals() (float64, float64)
}

// Named observers receive the same details and effective call ID on the
// shared live decode and on independent replays.
type toolDetailsObserver interface {
	ApplyToolDetails(name, callID string, details json.RawMessage)
}

// WorkingState is an event-derived running-usage accumulator with a bounded
// main-message ledger. Its owner serializes Apply/Reset/View; it has no timers,
// I/O or UI dependencies. Each local writer owns one instance.
type WorkingState struct {
	Active, Present, Current, WaitingTurn bool
	Started, Ended                        time.Time
	Turn                                  int
	CurrentTimestamp                      string
	Parts                                 map[int]workingPart
	Live                                  workingUsage
	Total                                 workingUsage
	Finished                              map[[32]byte]workingFinished
	Order                                 [][32]byte
	toolNames                             map[string]string
	Extensions                            WorkingUsageObserver
	NewExtensions                         func() WorkingUsageObserver
}

func (w *WorkingState) Reset() {
	factory := w.NewExtensions
	*w = WorkingState{NewExtensions: factory}
	if factory != nil {
		w.Extensions = factory()
	}
}

func workingNonnegative(n float64) float64 {
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0
	}
	return n
}
func workingJSONChars(raw json.RawMessage) int {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return utf16Length(string(raw))
	}
	// Encoding without HTML escapes closely follows JSON.stringify's size.
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
	return utf16Length(strings.TrimSuffix(b.String(), "\n"))
}
func workingDecode(raw json.RawMessage) (workingMessage, bool) {
	if len(raw) == 0 {
		return workingMessage{}, false
	}
	var m workingMessage
	err := json.Unmarshal(raw, &m)
	return m, err == nil && m.Role == "assistant"
}
func (w *WorkingState) begin() {
	if w.Current {
		return
	}
	if !w.WaitingTurn {
		w.Turn++
	}
	w.Turn = max(1, w.Turn)
	w.WaitingTurn = false
	w.Current = true
	w.CurrentTimestamp = ""
	w.Parts = make(map[int]workingPart)
	w.Live = workingUsage{}
}
func (w *WorkingState) estimate() float64 {
	chars := 0
	for _, p := range w.Parts {
		switch p.kind {
		case "text":
			chars += p.text
		case "thinking":
			chars += p.thinking
		case "toolCall":
			chars += p.name + p.arguments
		}
	}
	return math.Ceil(float64(chars) / 4)
}

// workingParts sizes at most workingPartLimit leading content blocks. Later
// blocks are never materialized, so a legal frame with a huge block array
// costs no more than the statistics it can contribute to.
func workingParts(content json.RawMessage) (map[int]workingPart, bool) {
	d := json.NewDecoder(bytes.NewReader(content))
	parts := map[int]workingPart{}
	switch t, err := d.Token(); {
	case err != nil:
		return nil, false
	case t == nil:
		return parts, true
	case t != json.Delim('['):
		return nil, false
	}
	for i := 0; i < workingPartLimit && d.More(); i++ {
		var c struct {
			Type, Text, Thinking, Name string
			Arguments                  json.RawMessage
		}
		if d.Decode(&c) != nil {
			return nil, false
		}
		p := workingPart{kind: c.Type, text: utf16Length(c.Text), thinking: utf16Length(c.Thinking), name: utf16Length(c.Name)}
		if c.Type == "toolCall" {
			p.arguments = workingJSONChars(c.Arguments)
		}
		parts[i] = p
	}
	return parts, true
}
func (m workingMessage) usage() workingUsage {
	u := m.Usage
	return workingUsage{workingNonnegative(u.Input) + workingNonnegative(u.CacheRead) + workingNonnegative(u.CacheWrite), workingNonnegative(u.Output)}
}
func (w *WorkingState) snapshot(m workingMessage) {
	if w.wasFinished(m) {
		return
	}
	w.begin()
	w.CurrentTimestamp = string(m.Timestamp)
	if parts, ok := workingParts(m.Content); ok {
		w.Parts = parts
	}
	if m.Usage != nil {
		w.Live = m.usage()
	}
}
func workingIdentity(m workingMessage) [32]byte {
	data, _ := json.Marshal(struct {
		ID        string
		Timestamp json.RawMessage
	}{m.ID, m.Timestamp})
	return sha256.Sum256(data)
}

func (w *WorkingState) wasFinished(m workingMessage) bool {
	if len(w.Finished) == 0 {
		return false
	}
	// The existing bounded completion ledger can reject a different message
	// identity without parsing and hashing its entire growing body. Messages
	// with reused/absent timestamps still require the full content check.
	identity := workingIdentity(m)
	for _, previous := range w.Finished {
		if previous.identity == identity {
			_, done := w.Finished[workingFingerprint(m)]
			return done
		}
	}
	return false
}

func workingFingerprint(m workingMessage) [32]byte {
	var content any
	_ = json.Unmarshal(m.Content, &content)
	data, _ := json.Marshal(struct {
		ID        string
		Timestamp json.RawMessage
		Content   any
	}{m.ID, m.Timestamp, content})
	return sha256.Sum256(data)
}
func (w *WorkingState) finish(m workingMessage) {
	key := workingFingerprint(m)
	previous, seen := w.Finished[key]
	old := previous.usage
	usage := old
	if m.Usage != nil {
		usage = m.usage()
	} else if !seen {
		// A missing usage object is not an authoritative zero-token result.
		parts, _ := workingParts(m.Content)
		tmp := WorkingState{Parts: parts}
		usage = workingUsage{w.Live.Input, math.Max(tmp.estimate(), w.Live.Output)}
	}
	if !seen {
		w.begin()
		if len(w.Order) == workingDedupLimit {
			delete(w.Finished, w.Order[0])
			copy(w.Order, w.Order[1:])
			w.Order = w.Order[:len(w.Order)-1]
		}
		w.Order = append(w.Order, key)
	}
	// Main input is the latest turn's context, not cumulative token usage.
	// Repeated finals for earlier turns must not replace the latest context.
	if !seen || (len(w.Order) > 0 && w.Order[len(w.Order)-1] == key) {
		w.Total.Input = usage.Input
	}
	w.Total.Output += usage.Output - old.Output
	maputil.Put(&w.Finished, key, workingFinished{usage: usage, identity: workingIdentity(m)})
	// A duplicate final for an earlier turn must not clear the next live turn.
	if !seen && (w.CurrentTimestamp == "" || w.CurrentTimestamp == string(m.Timestamp)) {
		w.Current = false
		w.CurrentTimestamp = ""
		w.Parts = nil
		w.Live = workingUsage{}
	}
}

// Apply handles an independent usage-only replay. Live sessions supply the
// already decoded event to apply, sharing the transcript's envelope.
func (w *WorkingState) Apply(raw json.RawMessage, now time.Time) {
	// Invalid transcript-only fields cannot suppress a valid usage event.
	var v struct {
		Type, ToolCallID, ParentToolCallID        string
		ToolName                                  json.RawMessage
		TurnIndex, Message, PartialResult, Result json.RawMessage
		AssistantMessageEvent                     struct {
			Type, Delta, Content     string
			ContentIndex             int
			Message, Error, ToolCall json.RawMessage
		}
	}
	if json.Unmarshal(raw, &v) != nil {
		return
	}
	e := event{TurnIndex: v.TurnIndex, Message: v.Message, PartialResult: v.PartialResult}
	e.Type, e.ToolCallID, e.Result = v.Type, v.ToolCallID, v.Result
	e.ParentToolCallID = v.ParentToolCallID
	if len(v.ToolName) != 0 {
		_ = json.Unmarshal(v.ToolName, &e.ToolName)
	}
	u := v.AssistantMessageEvent
	e.AssistantMessageEvent = assistantUpdate{Type: u.Type, Delta: u.Delta, Content: u.Content, ContentIndex: u.ContentIndex, Message: u.Message, Error: u.Error, ToolCall: u.ToolCall}
	w.apply(e, now)
}

// KnowsToolCall reports whether this run can attribute an unnamed result.
func (w *WorkingState) KnowsToolCall(id string) bool {
	return w.Active && w.toolName(id, "") != ""
}

// Keep names through tool_execution_end: the corresponding toolResult can
// repeat a snapshot under the inner call ID without repeating the name.
func (w *WorkingState) toolName(id, name string) string {
	if name == "" {
		return w.toolNames[id]
	}
	if id != "" && len(id) <= 4096 && len(name) <= 4096 {
		maputil.Put(&w.toolNames, id, name)
	}
	return name
}

func (w *WorkingState) observeToolDetails(e *event, observer toolDetailsObserver) {
	switch e.Type {
	case "message_start", "message_end":
		var m struct {
			Role, ToolName, ToolCallID string
			Details                    json.RawMessage
		}
		if json.Unmarshal(e.Message, &m) == nil && m.Role == "toolResult" {
			id := cmp.Or(m.ToolCallID, e.ToolCallID)
			name := w.toolName(id, cmp.Or(m.ToolName, e.ToolName))
			if e.Type == "message_end" {
				observer.ApplyToolDetails(name, id, m.Details)
			}
		}
		return
	case "tool_execution_start":
		w.toolName(e.ToolCallID, e.ToolName)
		return
	case "tool_execution_update", "tool_execution_end":
	default:
		return
	}
	var result struct {
		ToolCallID string
		Details    json.RawMessage
	}
	name := w.toolName(e.ToolCallID, e.ToolName)
	if r := e.decoded; r != nil {
		result.ToolCallID, result.Details = r.ToolCallID, r.Details
	} else {
		raw := e.Result
		if e.Type == "tool_execution_update" {
			raw = e.PartialResult
		}
		if json.Unmarshal(raw, &result) != nil {
			return
		}
	}
	id := cmp.Or(result.ToolCallID, e.ToolCallID)
	if id != e.ToolCallID {
		name = w.toolName(id, name)
	}
	observer.ApplyToolDetails(name, id, result.Details)
}

func (w *WorkingState) apply(event event, now time.Time) {
	var turn *int
	if len(event.TurnIndex) > 0 && json.Unmarshal(event.TurnIndex, &turn) != nil {
		return
	}
	if event.Type == "agent_start" {
		if !w.Active {
			w.Reset()
			w.Active, w.Present, w.Started = true, true, now
		}
		return
	}
	if !w.Active {
		return
	}
	if observer, ok := w.Extensions.(toolDetailsObserver); ok {
		w.observeToolDetails(&event, observer)
	} else if w.Extensions != nil {
		switch event.Type {
		case "tool_execution_update", "tool_execution_end":
			if event.raw != nil {
				// A raw-only observer still receives the exact original result.
				w.Apply(event.raw, now)
			} else if event.Type == "tool_execution_update" {
				w.Extensions.Apply(event.PartialResult, event.ToolCallID)
			} else {
				w.Extensions.Apply(event.Result, event.ToolCallID)
			}
		case "message_end":
			w.Extensions.Apply(event.Message, "")
		}
	}
	switch event.Type {
	case "agent_settled":
		w.toolNames = nil
		w.Active = false
		w.Ended = now
	case "turn_start":
		if turn != nil && *turn >= 0 {
			if *turn+1 <= w.Turn {
				return
			}
			w.Turn = *turn + 1
		} else {
			w.Turn++
		}
		w.Current = false
		w.Parts = nil
		w.Live = workingUsage{}
		w.WaitingTurn = true
	case "message_start", "message_end", "message_update":
		// Tool observers above may attribute nested results. Only parent
		// messages and deltas contribute to the main turn.
		if event.ParentToolCallID != "" {
			return
		}
		m, ok := workingDecode(event.Message)
		if m.ParentToolCallID != "" {
			return
		}
		if ok {
			if event.Type == "message_end" {
				w.finish(m)
			} else {
				w.snapshot(m)
			}
			return
		}
		if event.Type != "message_update" {
			return
		}
		u := event.AssistantMessageEvent
		if data, final := u.final(); final {
			if m, ok := workingDecode(data); ok && m.ParentToolCallID == "" {
				w.finish(m)
			}
			return
		}
		if u.ContentIndex < 0 || u.ContentIndex >= workingPartLimit {
			return
		}
		// Unknown variants must not start a turn or clear an existing estimate.
		var p workingPart
		if w.Current {
			p = w.Parts[u.ContentIndex]
		}
		switch u.Type {
		case "text_start":
			p = workingPart{kind: "text"}
		case "text_delta":
			p.kind, p.text = "text", p.text+utf16Length(u.Delta)
		case "text_end":
			p.kind, p.text = "text", utf16Length(u.Content)
		case "thinking_start":
			p = workingPart{kind: "thinking"}
		case "thinking_delta":
			p.kind, p.thinking = "thinking", p.thinking+utf16Length(u.Delta)
		case "thinking_end":
			p.kind, p.thinking = "thinking", utf16Length(u.Content)
		case "toolcall_start":
			p = workingPart{kind: "toolCall"}
		case "toolcall_delta":
			p.kind, p.arguments = "toolCall", p.arguments+utf16Length(u.Delta)
		case "toolcall_end":
			var call struct {
				Name      string
				Arguments json.RawMessage
			}
			if json.Unmarshal(u.ToolCall, &call) == nil {
				p = workingPart{kind: "toolCall", name: utf16Length(call.Name), arguments: workingJSONChars(call.Arguments)}
			}
		default:
			return
		}
		w.begin()
		w.Parts[u.ContentIndex] = p
	}
}

// View includes the latest main-turn context, cumulative output, current live
// estimate and optional capability usage. It does not expose replay ledgers.
func (w *WorkingState) View() view.Working {
	input, output := w.Total.Input, w.Total.Output
	if w.Current {
		if w.Live.Input > 0 {
			input = w.Live.Input
		}
		output += math.Max(w.Live.Output, w.estimate())
	}
	if w.Extensions != nil {
		i, o := w.Extensions.Totals()
		input += workingNonnegative(i)
		output += workingNonnegative(o)
	}
	// Even individually finite counters can overflow when added together.
	return view.Working{Active: w.Active, Present: w.Present, Started: w.Started, Ended: w.Ended, Turn: w.Turn, Input: workingNonnegative(input), Output: workingNonnegative(output)}
}

// Dismiss clears completed local statistics.
func (w *WorkingState) Dismiss() { w.Reset() }
