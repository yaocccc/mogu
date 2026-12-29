package agy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

const (
	maxLiveItemBytes = 512 << 10
	maxLiveToolBytes = 128 << 10
	maxLiveArgsBytes = 64 << 10
	liveTruncated    = "[output truncated]\n"
	maxLiveTurnBytes = 2 << 20
	maxLiveItems     = 128
	maxLiveDialogs   = 16
)

type turnProjector struct {
	op         string
	prompt     [sha256.Size]byte
	items      []view.Item
	outputIdx  int
	msgIdx     int // latest assistant, even if tools follow it
	msgSeq     int
	toolSeq    int
	textBuf    strings.Builder
	thinkBuf   strings.Builder
	toolIdx    map[string]int
	totalBytes int
	emitted    bool
	rpc        *promptState
}

func newTurnProjector(op, text string, images []view.Image) turnProjector {
	text = store.PromptText(text)
	imgs := slices.Clone(images)
	p := turnProjector{
		op: op, prompt: sha256.Sum256([]byte(text)),
		outputIdx: 1, msgIdx: -1, toolIdx: map[string]int{},
	}
	// ACP streams only output. Publish the prompt with the first output,
	// using a separate ordinal so prompt-only history can retire it alone.
	if strings.TrimSpace(text) != "" || len(imgs) > 0 {
		p.items = []view.Item{{ID: op + ":user", Role: "user", OperationID: op, Text: text, Images: imgs, MessageIndex: 1}}
		p.totalBytes = len(text)
		p.outputIdx = 2
	}
	return p
}

func (p *turnProjector) frame() *driver.LiveFrame {
	if len(p.items) < p.outputIdx {
		return nil
	}
	return &driver.LiveFrame{
		Items:        slices.Clone(p.items),
		MessageCount: p.outputIdx,
		PromptDigest: p.prompt,
	}
}

func liveTail(s string, limit int) string {
	start := max(0, len(s)-limit)
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func appendLiveText(buf *strings.Builder, add string) string {
	if buf.Len()+len(add) > maxLiveItemBytes {
		// Leave room for more deltas instead of copying half a MiB per token.
		// Reset starts fresh storage: older frames still reference the old string.
		const room = maxLiveItemBytes - len(liveTruncated)
		old := buf.String()
		buf.Reset()
		buf.WriteString(liveTruncated)
		if len(add) < room {
			buf.WriteString(liveTail(old, room-max(len(add), 64<<10)))
		} else {
			add = liveTail(add, room)
		}
	}
	buf.WriteString(add)
	return buf.String()
}

func (p *turnProjector) appendAssistantText(text string, thinking bool) bool {
	if text == "" {
		return false
	}
	p.emitted = true
	// ACP frames are bounded. Sanitize before taking a suffix so escape
	// sequences and multibyte characters cannot straddle the cut.
	add := store.Sanitize(text, 0)
	if add == "" {
		return false
	}
	if p.msgIdx < 0 || p.msgIdx != len(p.items)-1 {
		p.msgSeq++
		p.msgIdx = len(p.items)
		p.items = append(p.items, view.Item{
			ID:           fmt.Sprintf("%s:msg-%d", p.op, p.msgSeq),
			Role:         "assistant",
			MessageIndex: p.outputIdx,
		})
	}
	it := &p.items[p.msgIdx]
	field, buf := &it.Text, &p.textBuf
	if thinking {
		field, buf = &it.Thinking, &p.thinkBuf
	}
	before := len(*field)
	*field = appendLiveText(buf, add)
	if !thinking && p.rpc != nil {
		p.rpc.finalText = it.Text
	}
	p.totalBytes += len(*field) - before
	p.trim(p.msgIdx)
	return true
}

func (p *turnProjector) appendAssistant(text string, thinking bool) *driver.LiveFrame {
	if !p.appendAssistantText(text, thinking) {
		return nil
	}
	return p.frame()
}

func liveBytes(it *view.Item) int {
	return len(it.Text) + len(it.Thinking) + len(it.Arguments)
}

// Roll rows oldest first. For byte pressure, reclaim completed tool payloads
// before dropping old messages. Running tools are always the last resort.
func (p *turnProjector) oldest(keep int, dropRow bool) int {
	fallback := -1
	for i := range p.items {
		it := &p.items[i]
		if i == keep || i == p.msgIdx || it.Role == "user" {
			continue
		}
		if !dropRow && it.Role == "tool" && liveBytes(it) <= len(liveTruncated) {
			continue // replacing this payload with a marker saves nothing
		}
		if !it.Running && (dropRow || it.Role == "tool") {
			return i
		}
		if fallback < 0 || (!it.Running && p.items[fallback].Running) {
			fallback = i
		}
	}
	return fallback
}

// The prompt, latest assistant (both fields), current update and even a
// full window of markers always fit, so an over-budget frame has a victim.
func (p *turnProjector) trim(keep int) {
	for len(p.items) > maxLiveItems || p.totalBytes > maxLiveTurnBytes {
		dropRow := len(p.items) > maxLiveItems
		victim := p.oldest(keep, dropRow)
		it := &p.items[victim]
		p.totalBytes -= liveBytes(it)
		if !dropRow && it.Role == "tool" {
			it.Text, it.Arguments = liveTruncated, nil
			p.totalBytes += len(it.Text)
			continue
		}
		delete(p.toolIdx, it.ToolID)
		p.items = slices.Delete(p.items, victim, victim+1)
		if victim < keep {
			keep--
		}
		if victim < p.msgIdx {
			p.msgIdx--
		}
		for i := victim; i < len(p.items); i++ {
			if id := p.items[i].ToolID; id != "" {
				p.toolIdx[id] = i
			}
		}
	}
}

func (p *turnProjector) upsertTool(id, name string, args json.RawMessage, output string, status string) *driver.LiveFrame {
	p.emitted = true
	id = sanitizeToolID(id)
	if id == "" {
		for {
			p.toolSeq++
			id = fmt.Sprintf("%s:tool-%d", p.op, p.toolSeq)
			if _, used := p.toolIdx[id]; !used {
				break
			}
		}
	}
	idx, exists := p.toolIdx[id]
	if !exists {
		idx = len(p.items)
		id = strings.Clone(id)
		p.toolIdx[id] = idx
		p.textBuf.Reset()
		p.thinkBuf.Reset()
		p.items = append(p.items, view.Item{
			ID: id, Role: "tool", ToolID: id,
			MessageIndex: p.outputIdx, Running: true,
		})
	}

	it := &p.items[idx]
	before := liveBytes(it)
	changed := !exists
	if name := sanitizeLabel(name, 128); name != "" && name != it.ToolName {
		it.ToolName = strings.Clone(name)
		changed = true
	}
	if len(args) > 0 && len(args) <= maxLiveArgsBytes && !bytes.Equal(args, it.Arguments) {
		// extractToolArgs returns an owned buffer; published frames share it read-only.
		it.Arguments = args
		changed = true
	}
	clean := store.Sanitize(output, 0)
	if len(clean) > maxLiveToolBytes {
		clean = liveTruncated + liveTail(clean, maxLiveToolBytes-len(liveTruncated))
	}
	if clean != "" && clean != it.Text {
		it.Text = strings.Clone(clean)
		changed = true
	}
	if status != "" {
		done, failed := classifyToolStatus(status)
		running := !done
		if it.Running != running || it.HasResult != done || it.Error != failed {
			it.Running, it.HasResult, it.Error = running, done, failed
			changed = true
		}
	}
	if !changed {
		return nil
	}
	p.totalBytes += liveBytes(it) - before
	p.trim(idx)
	return p.frame()
}

type pendingDialog struct {
	token       string
	op          string
	promptID    uint64
	itemID      string
	req         *rpcRequest
	options     map[string]string // sanitized display label -> ACP optionId
	allowOnceID string            // non-empty iff request offered a single unambiguous allow_once option
	elicitation *elicitationState // non-nil for ACP elicitation/create questionnaires
}

func (ev rpcEvent) isTextChunk(sessionID string) bool {
	if ev.Request != nil || ev.Method != "session/update" {
		return false
	}
	su := ev.Update
	if su.SessionID != "" && su.SessionID != sessionID {
		return false
	}
	return (su.Kind == "agent_message_chunk" || su.Kind == "agent_thought_chunk") && su.Text != ""
}

type projectionWindow struct {
	afterFrame uint64
	throughSeq uint64
}

func (w projectionWindow) contains(frameSeq, seq uint64) bool {
	return frameSeq > w.afterFrame && seq > 0 && seq <= w.throughSeq
}

// Called with b.mu held. The pump owns stream order (including overlap
// markers), but the reader can already have removed the RPC from pending.
// Wait for its observer to publish the reply watermark, not for settlement:
// settlement itself waits for the pump.
func (b *binding) projectionWindowLocked() projectionWindow {
	p := b.proj.rpc
	switch {
	case b.proj.op == "":
		return projectionWindow{}
	case p == nil: // standalone projector, not attached to a request
		return projectionWindow{throughSeq: math.MaxUint64}
	case p.id == 0: // reserved, still checking settings
		return projectionWindow{}
	case b.c.isPending(p.id):
		return projectionWindow{afterFrame: p.frameSeq, throughSeq: math.MaxUint64}
	}
	b.mu.Unlock()
	<-p.replied
	b.mu.Lock()
	if b.proj.rpc != p {
		return projectionWindow{}
	}
	return projectionWindow{afterFrame: p.frameSeq, throughSeq: p.afterSeq}
}

type chunkPiece struct {
	frameSeq uint64
	seq      uint64
	text     string
	thinking bool
}

func (ev rpcEvent) chunk() chunkPiece {
	return chunkPiece{ev.FrameSeq, ev.Seq, ev.Update.Text, ev.Update.Kind == "agent_thought_chunk"}
}

func (b *binding) emitChunkBatch(chunks []chunkPiece) {
	if len(chunks) == 0 {
		return
	}
	b.mu.Lock()
	window := b.projectionWindowLocked()
	op := b.proj.op
	var frame *driver.LiveFrame
	changed := false
	for _, ch := range chunks {
		if window.contains(ch.frameSeq, ch.seq) && b.proj.appendAssistantText(ch.text, ch.thinking) {
			changed = true
		}
	}
	if changed {
		frame = b.proj.frame()
	}
	b.mu.Unlock()
	if frame != nil {
		b.emit(driver.Event{
			Kind:        driver.MessageUpdated,
			OperationID: op,
			Live:        frame,
		})
	}
}

func (b *binding) handleRPCEvent(ev rpcEvent) {
	if ev.promptReply != 0 {
		b.mu.Lock()
		b.resolveOverlapLocked(ev.promptReply)
		b.mu.Unlock()
		return
	}
	if ev.Request != nil {
		b.handleReverseRequest(ev)
		return
	}
	if ev.Method != "session/update" {
		return
	}
	b.handleSessionUpdate(ev)
}

func (b *binding) handleSessionUpdate(ev rpcEvent) {
	su := ev.Update
	if su.Kind == "" && len(ev.Params) > 0 {
		su, _ = parseSessionUpdate(ev.Params)
	}
	if su.Kind == "" || (su.SessionID != "" && su.SessionID != b.sessionID) {
		return
	}

	switch su.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		if su.Text != "" {
			ev.Update = su
			b.emitChunkBatch([]chunkPiece{ev.chunk()})
		}

	case "tool_call", "tool_call_update":
		var env struct {
			Update struct {
				ToolCallID string          `json:"toolCallId"`
				Title      string          `json:"title"`
				Kind       string          `json:"kind"`
				Status     string          `json:"status"`
				RawInput   json.RawMessage `json:"rawInput"`
				RawOutput  json.RawMessage `json:"rawOutput"`
				Content    json.RawMessage `json:"content"`
				Locations  []struct {
					Path string `json:"path"`
				} `json:"locations"`
			} `json:"update"`
		}
		if json.Unmarshal(ev.Params, &env) != nil {
			return
		}
		u := &env.Update
		name := deriveToolName(u.Title, u.Kind)
		args := extractToolArgs(u.RawInput, u.Locations)
		output := extractToolOutput(u.Content, u.RawOutput)
		b.mu.Lock()
		window := b.projectionWindowLocked()
		op := b.proj.op
		var frame *driver.LiveFrame
		if window.contains(ev.FrameSeq, ev.Seq) {
			frame = b.proj.upsertTool(u.ToolCallID, name, args, output, u.Status)
		}
		b.mu.Unlock()
		if frame != nil {
			b.emit(driver.Event{
				Kind:        driver.ToolUpdated,
				OperationID: op,
				Live:        frame,
			})
		}

	case "usage_update":
		b.handleUsageUpdate(ev)

	case "session_info_update":
		var env struct {
			Update struct {
				Title string `json:"title"`
			} `json:"update"`
		}
		if json.Unmarshal(ev.Params, &env) != nil {
			return
		}
		if title := strings.TrimSpace(store.Sanitize(env.Update.Title, 512)); title != "" && title != "New session" && title != b.src.Key.ID {
			if b.d != nil {
				b.d.titles.Forget(b.src.Key)
			}
			b.emit(driver.Event{
				Kind:         driver.NameUpdated,
				Text:         title,
				FallbackName: true,
			})
		}

	case "config_option_update":
		var env struct {
			Update struct {
				ConfigOptions []configOption `json:"configOptions"`
			} `json:"update"`
		}
		if json.Unmarshal(ev.Params, &env) != nil {
			env.Update.ConfigOptions = nil // invalidate in wire order, never merge a partial decode
		}
		if b.config.applyConfigOptions(env.Update.ConfigOptions, ev.Seq, "") {
			if st := b.stateUpdate(); st != nil {
				b.emit(driver.Event{Kind: driver.StateUpdated, State: st})
			}
		}
	}
}

// Do not wait for the reply observer to cancel a stale dialog. Remember
// the first valid request and compare it with the reply fence at settlement.
func (b *binding) recordDialogLocked(frameSeq, seq uint64) bool {
	p := b.proj.rpc
	if p == nil || p.id == 0 || frameSeq <= p.frameSeq || seq == 0 {
		return false
	}
	if p.firstDialog == 0 {
		p.firstDialog = seq
	}
	return true
}

func (b *binding) admitDialogLocked(frameSeq, seq uint64) bool {
	return b.recordDialogLocked(frameSeq, seq) &&
		b.promptActiveLocked(b.proj.op, b.promptID) && len(b.dialogs) < maxLiveDialogs
}

func (b *binding) handleReverseRequest(ev rpcEvent) {
	req := ev.Request
	if ev.Method == "elicitation/create" {
		b.handleElicitationRequest(ev)
		return
	}
	if ev.Method != "session/request_permission" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = req.Reject(ctx, -32601)
		return
	}
	var p struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			RawInput   json.RawMessage `json:"rawInput"`
			Locations  []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	cancelNow := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = req.CancelPermission(ctx)
	}
	if json.Unmarshal(ev.Params, &p) != nil {
		cancelNow()
		return
	}
	if p.SessionID == "" || p.SessionID != b.sessionID {
		cancelNow()
		return
	}

	// Count raw optionIds before filtering so an allow_once sharing an ID with
	// allow_always (or any other option) is never offered or auto-approved.
	idCounts := make(map[string]int, len(p.Options))
	malformed := false
	for _, opt := range p.Options {
		if strings.TrimSpace(opt.OptionID) == "" {
			malformed = true
			continue
		}
		idCounts[opt.OptionID]++
		if idCounts[opt.OptionID] > 1 {
			malformed = true
		}
		switch opt.Kind {
		case "allow_once", "allow_always", "reject_once", "reject_always":
		default:
			malformed = true
		}
	}

	// Strictly allow unique one-time options only (never allow_always / reject_always).
	var labels []string
	optMap := make(map[string]string, len(p.Options))
	var allowOnceID string
	allowOnceCount := 0
	allowOnceIncluded := false
	truncated := false
	for _, opt := range p.Options {
		if idCounts[opt.OptionID] != 1 {
			continue
		}
		var fallback string
		switch opt.Kind {
		case "allow_once":
			allowOnceCount++
			allowOnceID = opt.OptionID
			fallback = "Allow once"
		case "reject_once":
			fallback = "Reject once"
		default:
			continue
		}
		if len(labels) >= 64 {
			truncated = true
			continue
		}
		if opt.Kind == "allow_once" {
			allowOnceIncluded = true
		}
		label := strings.TrimSpace(store.Sanitize(opt.Name, 512))
		if label == "" {
			label = fallback
		}
		unique := label
		for n := 2; ; n++ {
			if _, exists := optMap[unique]; !exists {
				break
			}
			unique = fmt.Sprintf("%s (%d)", label, n)
		}
		optMap[unique] = opt.OptionID
		labels = append(labels, unique)
	}
	itemID := sanitizeToolID(p.ToolCall.ToolCallID)
	if !allowOnceIncluded {
		// A valid permission is execution evidence even when none of its
		// choices can be offered. Never select a persistent option.
		if !malformed && len(p.Options) != 0 && itemID != "" {
			b.mu.Lock()
			b.recordDialogLocked(ev.FrameSeq, ev.Seq)
			b.mu.Unlock()
		}
		cancelNow()
		return
	}
	canApproveOnce := allowOnceCount == 1 && !truncated && !malformed && itemID != ""
	if !canApproveOnce {
		allowOnceID = ""
	}

	title := strings.TrimSpace(store.Sanitize(p.ToolCall.Title, 512))
	if title == "" {
		title = "Permission required"
	}
	var msgParts []string
	if kind := strings.TrimSpace(store.Sanitize(p.ToolCall.Kind, 64)); kind != "" {
		msgParts = append(msgParts, "Action: "+kind)
	}
	for _, loc := range p.ToolCall.Locations {
		if lp := strings.TrimSpace(store.Sanitize(loc.Path, 512)); lp != "" {
			msgParts = append(msgParts, "Path: "+lp)
		}
		if len(msgParts) >= 6 {
			break
		}
	}
	if !isBlankJSON(p.ToolCall.RawInput) {
		preview := strings.TrimSpace(store.Sanitize(string(bytes.TrimSpace(p.ToolCall.RawInput)), 1024))
		if preview != "" {
			msgParts = append(msgParts, preview)
		}
	}
	message := strings.Join(msgParts, "\n")
	if message == "" {
		message = title
	}
	approvalType := mapApprovalType(p.ToolCall.Kind)

	b.mu.Lock()
	if !b.admitDialogLocked(ev.FrameSeq, ev.Seq) {
		b.mu.Unlock()
		cancelNow()
		return
	}
	op, promptID := b.proj.op, b.promptID
	b.nextDialog++
	token := fmt.Sprintf("agy-perm-%d", b.nextDialog)
	b.dialogs[token] = &pendingDialog{
		token:       token,
		op:          op,
		promptID:    promptID,
		itemID:      itemID,
		req:         req,
		options:     optMap,
		allowOnceID: allowOnceID,
	}
	b.mu.Unlock()

	b.emit(driver.Event{
		Kind:        driver.ApprovalRequested,
		OperationID: op,
		ItemID:      itemID,
		Dialog: &driver.Dialog{
			ID:             token,
			Method:         "select",
			Title:          title,
			Message:        message,
			ApprovalType:   approvalType,
			Options:        slices.Clone(labels),
			CanApproveOnce: canApproveOnce,
		},
	})
}

func mapApprovalType(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "execute", "command", "bash", "shell":
		return "command"
	case "edit", "write", "delete", "move":
		return "file_edit"
	default:
		return "permission"
	}
}

func extractContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var single struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &single) == nil && (single.Type == "" || single.Type == "text") && single.Text != "" {
		return single.Text
	}
	return ""
}

// isBlankJSON reports whether raw is empty, JSON null, or a semantically empty
// JSON object regardless of whitespace formatting (e.g. "{}", "{ }", "{\n\t}").
func isBlankJSON(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	return len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' &&
		len(bytes.TrimSpace(trimmed[1:len(trimmed)-1])) == 0
}

func extractToolArgs(rawInput json.RawMessage, locations []struct {
	Path string `json:"path"`
}) json.RawMessage {
	if clean := store.SanitizeJSON(rawInput, maxLiveArgsBytes); !isBlankJSON(clean) {
		return clean
	}
	if len(locations) > 0 {
		paths := make([]string, 0, min(len(locations), 16))
		for _, l := range locations {
			if p := strings.TrimSpace(store.Sanitize(l.Path, 512)); p != "" {
				paths = append(paths, p)
			}
			if len(paths) >= 16 {
				break
			}
		}
		if len(paths) > 0 {
			if b, err := json.Marshal(map[string]any{"paths": paths}); err == nil {
				return b
			}
		}
	}
	return nil
}

func extractToolOutput(content, rawOutput json.RawMessage) string {
	if len(content) > 0 {
		var items []struct {
			Type    string          `json:"type"`
			Text    string          `json:"text"`
			Path    string          `json:"path"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(content, &items) == nil && len(items) > 0 {
			var parts []string
			for _, it := range items {
				switch it.Type {
				case "content":
					if t := extractContentText(it.Content); t != "" {
						parts = append(parts, t)
					}
				case "diff":
					if it.Path != "" {
						parts = append(parts, "Updated "+store.Sanitize(it.Path, 512))
					}
				default:
					if it.Text != "" {
						parts = append(parts, it.Text)
					} else if t := extractContentText(it.Content); t != "" {
						parts = append(parts, t)
					}
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
	}
	if len(rawOutput) > 0 {
		var s string
		if json.Unmarshal(rawOutput, &s) == nil && s != "" {
			return s
		}
		if !isBlankJSON(rawOutput) {
			return string(bytes.TrimSpace(rawOutput))
		}
	}
	return ""
}

func deriveToolName(title, kind string) string {
	if t := sanitizeLabel(title, 128); t != "" {
		return t
	}
	if k := sanitizeLabel(kind, 64); k != "" {
		return k
	}
	return ""
}

func classifyToolStatus(status string) (done, failed bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed":
		return true, false
	case "failed", "error", "cancelled", "canceled", "rejected":
		return true, true
	default:
		return false, false
	}
}

func sanitizeLabel(s string, maxBytes int) string {
	s = strings.TrimSpace(store.Sanitize(s, maxBytes))
	return strings.ReplaceAll(s, "\n", " ")
}

func sanitizeToolID(id string) string {
	id = strings.TrimSpace(store.Sanitize(id, 128))
	if id == "" || strings.ContainsAny(id, " \t\n\r") {
		return ""
	}
	return id
}
