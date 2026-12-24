package session

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
)

// Historical metadata is a read-only projection, not backend state. In
// particular, model limits/URLs and live activity cannot be inferred from JSONL.
type previewMetadata struct {
	model    ModelInfo
	thinking string
	stats    Stats
}

type previewUsage struct {
	Input, Output, CacheRead, CacheWrite, TotalTokens int
	Cost                                              struct{ Total *float64 }
}

// Count native tool calls without retaining/decoding text, arguments or images.
// Legacy string content is valid history but contains no structured tool calls.
type previewContent int

func (p *previewContent) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var blocks []struct{ Type string }
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return err
	}
	*p = 0
	for _, part := range blocks {
		if part.Type == "toolCall" {
			*p++
		}
	}
	return nil
}

type previewFields struct {
	Provider, Model string
	Usage           json.RawMessage
}

type previewMessage struct {
	previewFields
	Role, StopReason string
	ParentToolCallID string `json:"parentToolCallId,omitempty"`
	Content          previewContent
	tokens           *int
}

// borrowRaw aliases slices directly into an already-owned message buffer
// without copying large payloads, falling back to a clone if the parent buffer
// is significantly larger (to avoid pinning dead bytes).
type borrowRaw struct {
	parentLen int
	dst       *json.RawMessage
}

func (b *borrowRaw) UnmarshalJSON(raw []byte) error {
	if b.parentLen <= len(raw)+4096 {
		*b.dst = raw
	} else {
		*b.dst = bytes.Clone(raw)
	}
	return nil
}

// The optional fields share the transcript decode on the active branch.
// A malformed optional field must never hide otherwise readable history.
func (e *entry) decodeMessage(m *message) error {
	n := len(e.Message)
	if p := e.preview; p != nil {
		if json.Unmarshal(e.Message, &struct {
			*message
			*previewFields
			Content   borrowRaw `json:"content"`
			Details   borrowRaw `json:"details,omitempty"`
			Timestamp borrowRaw `json:"timestamp"`
			Usage     borrowRaw `json:"usage,omitempty"`
		}{
			message:       m,
			previewFields: &p.previewFields,
			Content:       borrowRaw{parentLen: n, dst: &m.Content},
			Details:       borrowRaw{parentLen: n, dst: &m.Details},
			Timestamp:     borrowRaw{parentLen: n, dst: &m.Timestamp},
			Usage:         borrowRaw{parentLen: n, dst: &p.Usage},
		}) == nil {
			return nil
		}
		*m = message{}
		e.preview = nil
	}
	return json.Unmarshal(e.Message, &struct {
		*message
		Content   borrowRaw `json:"content"`
		Details   borrowRaw `json:"details,omitempty"`
		Timestamp borrowRaw `json:"timestamp"`
	}{
		message:   m,
		Content:   borrowRaw{parentLen: n, dst: &m.Content},
		Details:   borrowRaw{parentLen: n, dst: &m.Details},
		Timestamp: borrowRaw{parentLen: n, dst: &m.Timestamp},
	})
}

func (p *previewMetadata) addUsage(raw json.RawMessage, required bool) *int {
	stats := &p.stats
	if len(raw) == 0 || string(raw) == "null" {
		if required {
			stats.HasCost = false
		}
		return nil
	}
	var u previewUsage
	if json.Unmarshal(raw, &u) != nil || u.Input < 0 || u.Output < 0 || u.CacheRead < 0 || u.CacheWrite < 0 || u.TotalTokens < 0 {
		stats.HasCost = false
		return nil
	}
	stats.Input += u.Input
	stats.Output += u.Output
	stats.CacheRead += u.CacheRead
	stats.CacheWrite += u.CacheWrite
	if u.Cost.Total != nil && *u.Cost.Total >= 0 {
		stats.Cost += *u.Cost.Total
	} else {
		stats.HasCost = false
	}
	if n := cmp.Or(u.TotalTokens, u.Input+u.Output+u.CacheRead+u.CacheWrite); required && n > 0 {
		return &n
	}
	return nil
}

func previewString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

// BlankSessionThinking recovers metadata that Pi's startup ignores until the
// branch contains a conversation. Called before starting Pi; never use a
// stale tab preference after another writer has started a conversation.
func BlankSessionThinking(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Size() == 0 {
		return "", err
	}
	_, history, err := readPreviewHistory(path)
	if err != nil {
		return "", err
	}
	// Validate the entire branch without building display items or measuring tokens.
	branch, err := new(State).snapshotFromEntries(history.entries, history.leaf, false)
	if err != nil {
		return "", err
	}
	var level string
	for _, e := range branch.path { // leaf to root
		switch e.Type {
		case "message", "custom_message", "branch_summary", "compaction":
			return "", nil // native Pi restores conversation state
		case "thinking_level_change":
			if level == "" {
				level = previewString(e.ThinkingLevel)
			}
		}
	}
	return level, nil
}

func preparePreviewMetadata(entries []entry, branch *snapshotCache) *previewMetadata {
	out := &previewMetadata{stats: Stats{HasCost: true}}
	// Native totals cover every persisted entry, including other branches.
	for _, e := range entries {
		switch e.Type {
		case "usage", "compaction", "branch_summary":
			out.addUsage(e.Usage, false)
		case "message":
			out.stats.TotalMessages++
			m := e.preview
			if m == nil {
				continue
			} // authenticated spans retain settings only
			if m.Role == "" {
				// Inactive branches and cache hits need only a narrow summary.
				*m = previewMessage{}
				if json.Unmarshal(e.Message, m) != nil {
					m.Role = ""
					continue
				}
			}
			switch m.Role {
			case "user":
				out.stats.UserMessages++
			case "toolResult":
				out.stats.ToolResults++
				out.addUsage(m.Usage, false)
			case "assistant":
				out.stats.AssistantMessages++
				out.stats.ToolCalls += int(m.Content)
				m.tokens = out.addUsage(m.Usage, true)
			}
		}
	}
	out.stats.Total = out.stats.Input + out.stats.Output + out.stats.CacheRead + out.stats.CacheWrite

	var fallback ModelInfo
	modelChanged := false
	// Replay only this branch chronologically. A later context entry
	// invalidates the last measured usage, even if the new entry lacks it.
	for i := len(branch.path) - 1; i >= 0; i-- {
		e := &branch.path[i]
		switch e.Type {
		case "model_change":
			modelChanged = true
			out.model = ModelInfo{ID: previewString(e.ModelID), Provider: previewString(e.Provider)}
		case "thinking_level_change":
			out.thinking = previewString(e.ThinkingLevel)
		case "message":
			out.stats.ContextTokens = nil
			m := e.preview
			e.preview = nil
			if m != nil && m.Role == "assistant" {
				if e.ParentToolCallID == "" && m.ParentToolCallID == "" && m.Model != "" && m.Provider != "" {
					fallback = ModelInfo{ID: m.Model, Provider: m.Provider}
				}
				if m.StopReason != "aborted" && m.StopReason != "error" {
					out.stats.ContextTokens = m.tokens
				}
			}
		case "compaction", "branch_summary", "context_edit", "custom_message":
			out.stats.ContextTokens = nil
		}
	}
	if !modelChanged {
		out.model = fallback
	}
	return out
}
