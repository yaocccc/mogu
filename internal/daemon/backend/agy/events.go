package agy

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

const (
	maxSanitizedTextBytes = 256 << 10
	maxLiveItems          = 256
	maxToolJSONBytes      = 64 << 10
	maxCorrelationIDBytes = 2048
)

var ansiPattern = regexp.MustCompile(
	`\x1b\[[0-?]*[ -/]*[@-~]` +
		`|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)` +
		`|\x1b[P^_][^\x1b]*\x1b\\` +
		`|\x1b[@-Z\\-_]`,
)

// SanitizeText strips ANSI escape sequences, C0/C1 control characters (other
// than \n and \t), Unicode format controls (Cf), and invalid UTF-8 bytes,
// bounding the resulting string to maxSanitizedTextBytes.
func SanitizeText(s string) string {
	return SanitizeTextLimit(s, maxSanitizedTextBytes)
}

func SanitizeTextLimit(s string, maxBytes int) string {
	if s == "" || maxBytes <= 0 {
		return ""
	}
	s = strings.ToValidUTF8(s, "\uFFFD")
	if strings.IndexByte(s, '\x1b') >= 0 {
		s = ansiPattern.ReplaceAllString(s, "")
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for _, r := range s {
		if r == '\r' {
			continue
		}
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			continue
		}
		rl := utf8.RuneLen(r)
		if rl < 0 {
			r = '\uFFFD'
			rl = utf8.RuneLen(r)
		}
		if b.Len()+rl > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// validateCorrelationID enforces bounded, control-character-free native IDs so
// internal correlation uses the exact native identifier rather than a truncated
// display prefix.
func validateCorrelationID(raw string, allowEmpty bool) (string, error) {
	if raw == "" {
		if allowEmpty {
			return "", nil
		}
		return "", ErrProtocol
	}
	if len(raw) > maxCorrelationIDBytes || !utf8.ValidString(raw) {
		return "", ErrProtocol
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", ErrProtocol
		}
	}
	return raw, nil
}

func safeToolKind(s string) string {
	switch s {
	case "read", "edit", "delete", "move", "search", "execute", "think", "fetch", "switch_mode", "other":
		return s
	default:
		return "other"
	}
}

func safeToolStatus(s string) string {
	switch s {
	case "pending", "in_progress", "completed", "failed":
		return s
	default:
		return "pending"
	}
}

// safeToolSchema defines top-level scalar fields safe to project into Arguments
// for known local built-in tools. Unknown tools and rawOutput are never copied.
type safeToolSchema struct {
	strings map[string]int
	ints    map[string]bool
}

var knownSafeTools = map[string]safeToolSchema{
	"read_file": {
		strings: map[string]int{"path": 4096},
		ints:    map[string]bool{"line": true, "startLine": true, "endLine": true},
	},
	"edit_file": {
		strings: map[string]int{"path": 4096},
		ints:    map[string]bool{"line": true, "startLine": true, "endLine": true},
	},
	"write_file": {
		strings: map[string]int{"path": 4096},
		ints:    map[string]bool{"line": true},
	},
	"delete_file": {
		strings: map[string]int{"path": 4096},
	},
	"move_file": {
		strings: map[string]int{"path": 4096},
	},
	"list_dir": {
		strings: map[string]int{"path": 4096},
	},
	"grep": {
		strings: map[string]int{"path": 4096, "pattern": 1024, "glob": 1024},
	},
	"glob": {
		strings: map[string]int{"path": 4096, "pattern": 1024, "glob": 1024},
	},
	"search": {
		strings: map[string]int{"path": 4096, "pattern": 1024, "glob": 1024},
	},
}

func projectSafeToolArgs(toolName string, existing map[string]any, rawInput json.RawMessage) map[string]any {
	schema, known := knownSafeTools[toolName]
	if !known {
		return nil
	}
	if len(rawInput) == 0 || len(rawInput) > maxToolJSONBytes || string(rawInput) == "null" || !utf8.Valid(rawInput) {
		return existing
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(rawInput, &top) != nil || len(top) == 0 {
		return existing
	}
	var merged map[string]any
	for k, v := range existing {
		if merged == nil {
			merged = make(map[string]any, len(existing)+2)
		}
		merged[k] = v
	}
	for k, maxLen := range schema.strings {
		rawVal, ok := top[k]
		if !ok || len(rawVal) == 0 || rawVal[0] != '"' {
			continue
		}
		var s string
		if json.Unmarshal(rawVal, &s) != nil {
			continue
		}
		clean := SanitizeTextLimit(s, maxLen)
		if clean == "" {
			continue
		}
		if merged == nil {
			merged = make(map[string]any, 2)
		}
		merged[k] = clean
	}
	for k := range schema.ints {
		rawVal, ok := top[k]
		if !ok || len(rawVal) == 0 {
			continue
		}
		var n int
		if json.Unmarshal(rawVal, &n) != nil || n < 0 {
			continue
		}
		if merged == nil {
			merged = make(map[string]any, 2)
		}
		merged[k] = n
	}
	return merged
}

// ClassifyStopReason maps ACP v1 PromptResponse.stopReason values to Mogu
// TurnOutcome classifications without conflating limits, refusals, or unknown
// reasons with successful normal completion.
func ClassifyStopReason(stopReason string) (driver.TurnOutcome, string) {
	switch stopReason {
	case "end_turn":
		return driver.TurnCompleted, ""
	case "cancelled":
		return driver.TurnInterrupted, "cancelled"
	case "refusal":
		return driver.TurnFailed, "refusal"
	case "max_tokens":
		return driver.TurnFailed, "max_tokens"
	case "max_turn_requests":
		return driver.TurnFailed, "max_turn_requests"
	default:
		return driver.NoTurnEvidence, "unknown_stop_reason"
	}
}

type pendingPermission struct {
	req           *Request
	dialogID      string
	turnID        string
	itemID        string
	optionByLabel map[string]string
}

type toolState struct {
	itemIndex int
	fullID    string
	displayID string
	name      string
	title     string
	kind      string
	status    string
	safeArgs  map[string]any
	text      string
	locations []toolLocation
}

type toolLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

// Projector translates inbound ACP `session/update` notifications and
// `session/request_permission` reverse requests into attributable, sanitized
// Mogu `driver.Event` values bound to a fixed `{Key, Epoch}` and monotonic `Seq`.
type Projector struct {
	mu      sync.Mutex
	src     driver.Source
	cfg     *ConfigController
	seq     uint64
	replay  bool
	replays []driver.Record

	items           []view.Item
	defaultMsgIdx   int
	defaultThinkIdx int
	msgItemByID     map[string]int
	thinkItemByID   map[string]int
	toolsByID       map[string]*toolState
	displayIDs      map[string]string
	nextDisplayID   uint64
	permissions     map[string]*pendingPermission
}

func NewProjector(src driver.Source, cfg *ConfigController) *Projector {
	return &Projector{
		src:             src,
		cfg:             cfg,
		defaultMsgIdx:   -1,
		defaultThinkIdx: -1,
		msgItemByID:     make(map[string]int),
		thinkItemByID:   make(map[string]int),
		toolsByID:       make(map[string]*toolState),
		displayIDs:      make(map[string]string),
		permissions:     make(map[string]*pendingPermission),
	}
}

func (p *Projector) Source() driver.Source { return p.src }

func (p *Projector) SetReplaying(replaying bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replay = replaying
}

func (p *Projector) ReplayedRecords() []driver.Record {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.replays)
}

func (p *Projector) ResetTurnDisplay() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.items = nil
	p.defaultMsgIdx = -1
	p.defaultThinkIdx = -1
	clear(p.msgItemByID)
	clear(p.thinkItemByID)
	clear(p.toolsByID)
	clear(p.displayIDs)
	p.nextDisplayID = 0
}

func (p *Projector) displayTokenLocked(scope, fullID string) string {
	if len(fullID) <= 96 && !strings.HasPrefix(fullID, "id#") {
		return fullID
	}
	compound := scope + "\x00" + fullID
	if tok, ok := p.displayIDs[compound]; ok {
		return tok
	}
	p.nextDisplayID++
	tok := fmt.Sprintf("id#%d", p.nextDisplayID)
	p.displayIDs[compound] = tok
	return tok
}

func (p *Projector) stampLocked(ev driver.Event) driver.Event {
	p.seq++
	ev.Source = p.src
	ev.Seq = p.seq
	return ev
}

func (p *Projector) NextEvent(ev driver.Event) driver.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stampLocked(ev)
}

func (p *Projector) liveFrameLocked() *driver.LiveFrame {
	cloned := make([]view.Item, len(p.items))
	for i, it := range p.items {
		c := it
		c.Arguments = slices.Clone(it.Arguments)
		c.Details = slices.Clone(it.Details)
		c.Freeze()
		cloned[i] = c
	}
	return &driver.LiveFrame{Items: cloned}
}

func (p *Projector) HandleUpdate(raw json.RawMessage) ([]driver.Event, error) {
	return p.HandleUpdateAt(raw, 0)
}

func (p *Projector) HandleUpdateAt(raw json.RawMessage, ingressSeq uint64) ([]driver.Event, error) {
	var env struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &env) != nil || env.SessionID == "" || len(env.Update) == 0 {
		return nil, ErrProtocol
	}
	if env.SessionID != p.src.Key.ID {
		// Never cross-attribute updates belonging to another session ID.
		return nil, nil
	}
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(env.Update, &head) != nil || head.SessionUpdate == "" {
		return nil, ErrProtocol
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.replay {
		p.collectReplayLocked(head.SessionUpdate, env.Update)
		return nil, nil
	}

	switch head.SessionUpdate {
	case "agent_message_chunk":
		var chunk struct {
			MessageID string `json:"messageId"`
			Content   struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(env.Update, &chunk) != nil {
			return nil, ErrProtocol
		}
		if chunk.Content.Type != "text" {
			return nil, nil
		}
		msgID, err := validateCorrelationID(chunk.MessageID, true)
		if err != nil {
			return nil, err
		}
		delta := SanitizeTextLimit(chunk.Content.Text, 64<<10)
		if delta == "" {
			return nil, nil
		}
		var idx int
		var ok bool
		if msgID == "" {
			idx, ok = p.defaultMsgIdx, p.defaultMsgIdx >= 0
		} else {
			idx, ok = p.msgItemByID[msgID]
		}
		if !ok {
			if len(p.items) >= maxLiveItems {
				return nil, nil
			}
			idx = len(p.items)
			itemID := "agy-msg-default"
			if msgID != "" {
				itemID = "agy-msg-" + p.displayTokenLocked("msg", msgID)
			}
			p.items = append(p.items, view.Item{
				ID:   itemID,
				Role: "assistant",
			})
			if msgID == "" {
				p.defaultMsgIdx = idx
			} else {
				p.msgItemByID[msgID] = idx
			}
		}
		p.items[idx].Text = SanitizeTextLimit(p.items[idx].Text+delta, maxSanitizedTextBytes)
		return []driver.Event{p.stampLocked(driver.Event{
			Kind: driver.MessageUpdated,
			Live: p.liveFrameLocked(),
		})}, nil

	case "agent_thought_chunk":
		var chunk struct {
			MessageID string `json:"messageId"`
			Content   struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(env.Update, &chunk) != nil {
			return nil, ErrProtocol
		}
		if chunk.Content.Type != "text" {
			return nil, nil
		}
		msgID, err := validateCorrelationID(chunk.MessageID, true)
		if err != nil {
			return nil, err
		}
		delta := SanitizeTextLimit(chunk.Content.Text, 64<<10)
		if delta == "" {
			return nil, nil
		}
		var idx int
		var ok bool
		if msgID == "" {
			idx, ok = p.defaultThinkIdx, p.defaultThinkIdx >= 0
		} else {
			idx, ok = p.thinkItemByID[msgID]
		}
		if !ok {
			if len(p.items) >= maxLiveItems {
				return nil, nil
			}
			idx = len(p.items)
			itemID := "agy-thought-default"
			if msgID != "" {
				itemID = "agy-thought-" + p.displayTokenLocked("thought", msgID)
			}
			p.items = append(p.items, view.Item{
				ID:   itemID,
				Role: "thinking",
			})
			if msgID == "" {
				p.defaultThinkIdx = idx
			} else {
				p.thinkItemByID[msgID] = idx
			}
		}
		p.items[idx].Thinking = SanitizeTextLimit(p.items[idx].Thinking+delta, maxSanitizedTextBytes)
		return []driver.Event{p.stampLocked(driver.Event{
			Kind: driver.MessageUpdated,
			Live: p.liveFrameLocked(),
		})}, nil

	case "tool_call", "tool_call_update":
		ev, ok, err := p.handleToolUpdateLocked(head.SessionUpdate == "tool_call", env.Update)
		if err != nil || !ok {
			return nil, err
		}
		return []driver.Event{ev}, nil

	case "session_info_update":
		var info struct {
			Title *string `json:"title"`
		}
		if json.Unmarshal(env.Update, &info) != nil {
			return nil, ErrProtocol
		}
		if info.Title == nil {
			return nil, nil
		}
		return []driver.Event{p.stampLocked(driver.Event{
			Kind: driver.NameUpdated,
			Text: SanitizeTextLimit(*info.Title, 1024),
		})}, nil

	case "usage_update":
		var usage struct {
			Used *int `json:"used"`
			Size *int `json:"size"`
		}
		if json.Unmarshal(env.Update, &usage) != nil {
			return nil, ErrProtocol
		}
		if usage.Used == nil || usage.Size == nil || *usage.Used < 0 || *usage.Size <= 0 {
			return nil, nil
		}
		used, size := *usage.Used, *usage.Size
		return []driver.Event{p.stampLocked(driver.Event{
			Kind: driver.StateUpdated,
			Display: &driver.DisplayUpdate{
				ContextTokens: &used,
				ContextWindow: &size,
			},
		})}, nil

	case "config_option_update":
		var cu struct {
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		if json.Unmarshal(env.Update, &cu) != nil {
			return nil, ErrProtocol
		}
		snap, err := ParseConfigOptions(cu.ConfigOptions)
		if err != nil {
			return nil, err
		}
		if p.cfg != nil {
			p.cfg.ObserveNotificationAt(snap, ingressSeq)
		}
		if snap.HasThinking {
			th := snap.CurrentThinking
			return []driver.Event{p.stampLocked(driver.Event{
				Kind:  driver.StateUpdated,
				State: &driver.StateUpdate{Thinking: &th},
			})}, nil
		}
		return nil, nil

	case "current_mode_update":
		var mu struct {
			CurrentModeID string `json:"currentModeId"`
		}
		if json.Unmarshal(env.Update, &mu) != nil {
			return nil, ErrProtocol
		}
		if p.cfg != nil && mu.CurrentModeID != "" {
			p.cfg.ObserveModeAt(mu.CurrentModeID, ingressSeq)
		}
		return nil, nil

	default:
		// Ignore unknown or unadvertised sessionUpdate variants safely.
		return nil, nil
	}
}

func (p *Projector) collectReplayLocked(kind string, raw json.RawMessage) {
	if kind != "user_message_chunk" && kind != "agent_message_chunk" {
		return
	}
	var chunk struct {
		MessageID string `json:"messageId"`
		Content   struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &chunk) != nil || chunk.Content.Type != "text" {
		return
	}
	role := "assistant"
	if kind == "user_message_chunk" {
		role = "user"
	}
	msgID, err := validateCorrelationID(chunk.MessageID, true)
	if err != nil {
		return
	}
	text := SanitizeText(chunk.Content.Text)
	id := cmp.Or(msgID, fmt.Sprintf("replay-%d", len(p.replays)))
	if n := len(p.replays); n > 0 && p.replays[n-1].ID == id && p.replays[n-1].Role == role {
		p.replays[n-1].Text = SanitizeText(p.replays[n-1].Text + text)
		return
	}
	var parent string
	if len(p.replays) > 0 {
		parent = p.replays[len(p.replays)-1].ID
	}
	p.replays = append(p.replays, driver.Record{
		ID:     id,
		Parent: parent,
		Role:   role,
		Text:   text,
	})
}

func (p *Projector) handleToolUpdateLocked(create bool, raw json.RawMessage) (driver.Event, bool, error) {
	var payload struct {
		ToolCallID string          `json:"toolCallId"`
		Title      *string         `json:"title"`
		Name       *string         `json:"name"`
		Kind       *string         `json:"kind"`
		Status     *string         `json:"status"`
		RawInput   json.RawMessage `json:"rawInput"`
		RawOutput  json.RawMessage `json:"rawOutput"`
		Locations  []struct {
			Path string `json:"path"`
			Line *int   `json:"line"`
		} `json:"locations"`
		Content []struct {
			Type    string  `json:"type"`
			Path    string  `json:"path"`
			OldText *string `json:"oldText"`
			NewText *string `json:"newText"`
			Content *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.ToolCallID == "" {
		return driver.Event{}, false, ErrProtocol
	}
	fullID, err := validateCorrelationID(payload.ToolCallID, false)
	if err != nil {
		return driver.Event{}, false, err
	}
	st, ok := p.toolsByID[fullID]
	if !ok {
		if len(p.items) >= maxLiveItems {
			return driver.Event{}, false, nil
		}
		dispID := p.displayTokenLocked("tool", fullID)
		st = &toolState{
			itemIndex: len(p.items),
			fullID:    fullID,
			displayID: dispID,
			status:    "pending",
			kind:      "other",
		}
		p.items = append(p.items, view.Item{
			ID:     "agy-tool-" + dispID,
			Role:   "tool",
			ToolID: dispID,
		})
		p.toolsByID[fullID] = st
	} else if create {
		// Repeated tool_call for an existing full ID updates in place without duplicating cards.
	}
	if payload.Name != nil && *payload.Name != "" {
		st.name = SanitizeTextLimit(*payload.Name, 128)
	}
	if payload.Title != nil {
		st.title = SanitizeTextLimit(*payload.Title, 512)
	}
	if payload.Kind != nil && *payload.Kind != "" {
		st.kind = safeToolKind(*payload.Kind)
	}
	if payload.Status != nil && *payload.Status != "" {
		st.status = safeToolStatus(*payload.Status)
	}
	if len(payload.RawInput) > 0 && string(payload.RawInput) != "null" {
		st.safeArgs = projectSafeToolArgs(st.name, st.safeArgs, payload.RawInput)
	} else if _, known := knownSafeTools[st.name]; !known {
		st.safeArgs = nil
	}
	if payload.Locations != nil {
		locs := make([]toolLocation, 0, min(len(payload.Locations), 32))
		for _, loc := range payload.Locations {
			if len(locs) >= 32 {
				break
			}
			cleanPath := SanitizeTextLimit(loc.Path, 4096)
			if cleanPath != "" {
				locs = append(locs, toolLocation{Path: cleanPath, Line: loc.Line})
			}
		}
		st.locations = locs
	}
	if payload.Content != nil {
		var parts []string
		for _, item := range payload.Content {
			switch item.Type {
			case "content":
				if item.Content != nil && item.Content.Type == "text" {
					txt := SanitizeTextLimit(item.Content.Text, 64<<10)
					if txt != "" {
						parts = append(parts, txt)
					}
				}
			case "diff":
				// Display-only diff formatting: never stat, read, or patch the path on disk.
				path := SanitizeTextLimit(item.Path, 4096)
				oldStr := ""
				if item.OldText != nil {
					oldStr = SanitizeTextLimit(*item.OldText, 32<<10)
				}
				newStr := ""
				if item.NewText != nil {
					newStr = SanitizeTextLimit(*item.NewText, 32<<10)
				}
				parts = append(parts, formatDisplayDiff(path, oldStr, newStr))
			}
		}
		st.text = SanitizeTextLimit(strings.Join(parts, "\n"), maxSanitizedTextBytes)
	}

	var argsJSON json.RawMessage
	if len(st.safeArgs) > 0 {
		argsJSON, _ = json.Marshal(st.safeArgs)
	}

	toolName := cmp.Or(st.name, st.title, "tool")
	running := st.status == "pending" || st.status == "in_progress"
	finished := st.status == "completed" || st.status == "failed"
	failed := st.status == "failed"

	detailsMap := map[string]any{
		"kind":   st.kind,
		"status": st.status,
	}
	if st.title != "" {
		detailsMap["title"] = st.title
	}
	if len(st.locations) > 0 {
		detailsMap["locations"] = st.locations
	}
	detailsJSON, _ := json.Marshal(detailsMap)

	it := &p.items[st.itemIndex]
	it.ToolName = toolName
	it.ToolHint = st.title
	it.Arguments = argsJSON
	it.Details = detailsJSON
	it.Text = st.text
	it.Running = running
	it.HasResult = finished
	it.Error = failed

	return p.stampLocked(driver.Event{
		Kind:   driver.ToolUpdated,
		ItemID: st.displayID,
		Text:   st.text,
		Display: &driver.DisplayUpdate{
			ToolName:  toolName,
			Arguments: slices.Clone(argsJSON),
			Details:   slices.Clone(detailsJSON),
			Finished:  finished,
			Failed:    failed,
		},
		Live: p.liveFrameLocked(),
	}), true, nil
}

func formatDisplayDiff(path, oldText, newText string) string {
	var b strings.Builder
	b.WriteString("--- a/")
	b.WriteString(strings.TrimPrefix(path, "/"))
	b.WriteByte('\n')
	b.WriteString("+++ b/")
	b.WriteString(strings.TrimPrefix(path, "/"))
	b.WriteByte('\n')
	if oldText != "" {
		for line := range strings.SplitSeq(strings.TrimSuffix(oldText, "\n"), "\n") {
			b.WriteString("- ")
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	if newText != "" {
		for line := range strings.SplitSeq(strings.TrimSuffix(newText, "\n"), "\n") {
			b.WriteString("+ ")
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return SanitizeTextLimit(b.String(), 64<<10)
}

// HandlePermission maps an inbound `session/request_permission` reverse request
// into a strictly one-time Mogu `ApprovalRequested` event. Permanent grants
// (`allow_always`, `reject_always`) are stripped; requests without a verified
// turnID or representable one-time options are cancelled immediately at source.
func (p *Projector) HandlePermission(ctx context.Context, req *Request, raw json.RawMessage, turnID string) (*driver.Event, error) {
	if req == nil {
		return nil, ErrProtocol
	}
	var params struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string `json:"toolCallId"`
			Title      string `json:"title"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &params) != nil || params.SessionID == "" {
		_ = req.Reject(ctx, -32602)
		return nil, ErrProtocol
	}
	p.mu.Lock()
	replaying := p.replay
	openCount := len(p.permissions)
	p.mu.Unlock()

	if replaying || params.SessionID != p.src.Key.ID || turnID == "" || openCount >= 16 {
		_ = req.CancelPermission(ctx)
		return nil, nil
	}

	optionByLabel := make(map[string]string, 2)
	var labels []string
	var hasAllowOnce, hasRejectOnce bool
	for _, opt := range params.Options {
		// Never expose permanent grants (`allow_always` / `reject_always`).
		if opt.Kind != "allow_once" && opt.Kind != "reject_once" {
			continue
		}
		if opt.OptionID == "" {
			continue
		}
		label := SanitizeTextLimit(strings.TrimSpace(opt.Name), 512)
		if label == "" {
			continue
		}
		if _, dup := optionByLabel[label]; dup {
			continue
		}
		optionByLabel[label] = opt.OptionID
		labels = append(labels, label)
		if opt.Kind == "allow_once" {
			hasAllowOnce = true
		}
		if opt.Kind == "reject_once" {
			hasRejectOnce = true
		}
	}
	if !hasAllowOnce || !hasRejectOnce || len(labels) < 2 {
		_ = req.CancelPermission(ctx)
		return nil, nil
	}

	rawToolID, err := validateCorrelationID(params.ToolCall.ToolCallID, true)
	if err != nil {
		_ = req.Reject(ctx, -32602)
		return nil, err
	}
	title := cmp.Or(SanitizeTextLimit(params.ToolCall.Title, 512), "Permission required")
	dlgID := rand.Text()

	p.mu.Lock()
	defer p.mu.Unlock()
	itemID := "permission"
	if rawToolID != "" {
		itemID = p.displayTokenLocked("tool", rawToolID)
	}
	p.permissions[dlgID] = &pendingPermission{
		req:           req,
		dialogID:      dlgID,
		turnID:        turnID,
		itemID:        itemID,
		optionByLabel: optionByLabel,
	}
	ev := p.stampLocked(driver.Event{
		Kind:   driver.ApprovalRequested,
		TurnID: turnID,
		ItemID: itemID,
		Dialog: &driver.Dialog{
			ID:             dlgID,
			Method:         "select",
			Title:          title,
			Message:        title,
			Options:        slices.Clone(labels),
			CanApproveOnce: false, // Directory trust must never auto-approve Agy requests.
		},
	})
	return &ev, nil
}

// AnswerPermission resolves a tracked one-time permission occurrence at most
// once. Competing answers after resolution or cancellation fail with ErrClosed.
func (p *Projector) AnswerPermission(ctx context.Context, a driver.Answer) (*driver.Event, error) {
	if a.Source != p.src || a.ID == "" {
		return nil, driver.ErrClosed
	}
	p.mu.Lock()
	perm := p.permissions[a.ID]
	if perm == nil || perm.turnID != a.TurnID || perm.itemID != a.ItemID {
		p.mu.Unlock()
		return nil, driver.ErrClosed
	}
	var payload any
	if a.Cancelled {
		payload = map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
	} else if a.Value != nil {
		optID, ok := perm.optionByLabel[*a.Value]
		if !ok {
			p.mu.Unlock()
			return nil, driver.ErrAnswerNotWritten
		}
		payload = map[string]any{
			"outcome": map[string]string{
				"outcome":  "selected",
				"optionId": optID,
			},
		}
	} else {
		p.mu.Unlock()
		return nil, driver.ErrAnswerNotWritten
	}
	delete(p.permissions, a.ID)
	p.mu.Unlock()

	if err := perm.req.Reply(ctx, payload); err != nil {
		if errors.Is(err, ErrStale) || errors.Is(err, ErrClosed) {
			return nil, driver.ErrClosed
		}
		return nil, errors.Join(driver.ErrDeliveryUnknown, err)
	}
	p.mu.Lock()
	ended := p.stampLocked(driver.Event{
		Kind:   driver.ApprovalEnded,
		TurnID: perm.turnID,
		ItemID: perm.itemID,
		Dialog: &driver.Dialog{ID: perm.dialogID},
	})
	p.mu.Unlock()
	return &ended, nil
}

// CancelAllPermissions explicitly cancels every pending permission request on
// the session (required by ACP v1 before/during `session/cancel`).
func (p *Projector) CancelAllPermissions(ctx context.Context) []driver.Event {
	p.mu.Lock()
	batch := make([]*pendingPermission, 0, len(p.permissions))
	for id, perm := range p.permissions {
		batch = append(batch, perm)
		delete(p.permissions, id)
	}
	p.mu.Unlock()

	var ended []driver.Event
	for _, perm := range batch {
		_ = perm.req.CancelPermission(ctx)
		p.mu.Lock()
		ended = append(ended, p.stampLocked(driver.Event{
			Kind:   driver.ApprovalEnded,
			TurnID: perm.turnID,
			ItemID: perm.itemID,
			Dialog: &driver.Dialog{ID: perm.dialogID},
		}))
		p.mu.Unlock()
	}
	return ended
}
