package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
)

type streamItem struct {
	kind, text, tool, command string
	fileArgs, fileDetails     json.RawMessage
	done, clipped             bool
	size                      int
	// The pump copies map values, so keep the append-only builder by pointer.
	// Each published string remains a valid snapshot of its prefix.
	buffer *strings.Builder
}

// Leave room for assistant text, other tool output and terminal results.
// Replacing an earlier preview releases its share of the stream budget.
func (b *binding) filePreviewBudget(prior streamItem) int {
	return min(256<<10, max(1, (2<<20)-b.streamBytes+prior.size))
}

type notification struct {
	ThreadID, TurnID, ItemID, Delta string
	Changes                         []fileChange
	RequestID                       json.RawMessage
	Turn                            struct{ ID, Status string }
	Item                            struct {
		native.CollabFields
		Type, ID, Text, Command, Status, Tool, Server string
		Delivery, Phase                               string
		AggregatedOutput                              *string
		Content, Arguments                            json.RawMessage
		EnvironmentID                                 *string
		Changes                                       []fileChange
	}
	Status             struct{ Type string }
	WillRetry          *bool
	FromModel, ToModel string
	TokenUsage         struct {
		Last, Total        tokenCounts
		ModelContextWindow *int
	}
}

const maxOutbox = 128

// Only the event pump publishes to events. Saturation poisons this binding;
// dropping a terminal or permission event while staying writable is unsafe.
func (b *binding) publish(e driver.Event) bool { return b.enqueue(e, false) }

func (b *binding) outboxLen() int { return len(b.outbox) - b.outHead }

func (b *binding) popOutbox() {
	b.outbox[b.outHead] = driver.Event{}
	b.outHead++
	if b.outHead == len(b.outbox) {
		b.outbox, b.outHead = b.outbox[:0], 0
	} else if b.outHead >= cap(b.outbox)/2 {
		n := copy(b.outbox, b.outbox[b.outHead:])
		clear(b.outbox[n:])
		b.outbox, b.outHead = b.outbox[:n], 0
	}
}

// Only cumulative delta snapshots can replace the unsent tail, never a start,
// completion, patch, question or approval. Never mutate an event after send.
func (b *binding) enqueue(e driver.Event, delta bool) bool {
	e.Source = b.src
	if b.outboxLen() > 0 && delta && b.deltaTail {
		last := &b.outbox[len(b.outbox)-1]
		if last.Kind == e.Kind && last.TurnID == e.TurnID && last.ItemID == e.ItemID {
			e.Seq = last.Seq
			*last = e
			return true
		}
	}
	b.seq++
	e.Seq = b.seq
	if b.outboxLen() == 0 {
		select {
		case b.events <- e:
			return true
		default:
		}
	}
	if b.outboxLen()+len(b.events) >= maxOutbox {
		return false
	}
	b.outbox = append(b.outbox, e)
	b.deltaTail = delta
	return true
}

func (b *binding) queueDialogEventsLocked(evs ...driver.Event) {
	b.dialogQueue = append(b.dialogQueue, evs...)
	select {
	case b.dialogWake <- struct{}{}:
	default:
	}
}

func (b *binding) flushDialogEvents() bool {
	b.mu.Lock()
	if len(b.dialogQueue) == 0 {
		b.mu.Unlock()
		return true
	}
	queued := b.dialogQueue
	b.dialogQueue = nil
	b.mu.Unlock()
	for _, ev := range queued {
		if !b.publish(ev) {
			return false
		}
	}
	return true
}

func (b *binding) pump() {
	defer close(b.pumpDone)
	defer close(b.events)
	questions := questionnaire.Pump{Emit: b.publish}
	defer func() {
		if b.mcp.revoke != nil {
			b.mcp.revoke()
			questions.Withdraw()
		}
		questions.Close()
		b.mu.Lock()
		b.unknown = true
		// Only the pump knows when the last queued terminal has been read.
		if b.compact != nil {
			close(b.compact.result)
		}
		for _, d := range b.dialogs {
			d.timer.Stop()
		}
		clear(b.dialogs)
		b.dialogQueue = nil
		clear(b.commands)
		b.commands = nil
		b.signal()
		b.mu.Unlock()
		select {
		case <-b.done:
		default:
			_ = b.c.Close()
		}
		// A native exit must not discard already accepted controls.
		// Explicit Close cancels delivery.
		pending := b.outbox[b.outHead:]
		b.outbox, b.outHead = nil, 0
		for _, e := range pending {
			select {
			case b.events <- e:
			case <-b.done:
				return
			}
		}
	}()
	var exited <-chan struct{}
	if b.mcp.revoke != nil {
		exited = b.c.Done()
	}
	for {
		if !b.flushDialogEvents() {
			return
		}
		// Like native approvals, a questionnaire must not accept an answer
		// ahead of an already received item/turn completion or withdrawal.
		if cmd := questions.TakeReady(b.processed); cmd != nil {
			b.mu.Lock()
			turn := b.active
			live := turn != "" && !b.closed && !b.unknown && turn != b.mcp.stopped && b.c.Err() == nil
			b.mu.Unlock()
			if !live || cmd.StartCancelled() {
				cmd.Reject()
			} else if !questions.Handle(*cmd, turn) {
				return
			}
		}
		inbox := questions.Inbox(b.mcp.inbox)
		var out chan driver.Event
		var first driver.Event
		if b.outboxLen() > 0 {
			out, first = b.events, b.outbox[b.outHead]
		}
		// Leave bursts in the byte-bounded RPC queue, whose pump keeps
		// reading replies even when the actor stalls. Reserve headroom
		// for a single frame to withdraw multiple dialogs before publishing.
		in := b.c.Events()
		dialogWake := b.dialogWake
		if b.outboxLen()+len(b.events) >= maxOutbox/2 {
			in, inbox, dialogWake = nil, nil, nil
		}
		select {
		case <-b.done:
			return
		case <-exited:
			// A stalled actor can delay delivery of the native tail. The
			// credential must not survive until that backlog is drained.
			b.mcp.revoke()
			exited = nil
		case <-questions.Cancelled():
			if !questions.Withdraw() {
				return
			}
		case cmd := <-inbox:
			questions.Stage(cmd, b.c.Received())
		case <-dialogWake:
			if !b.flushDialogEvents() {
				return
			}
		case out <- first:
			b.popOutbox()
		case ev, ok := <-in:
			if !ok {
				return
			}
			if !b.flushDialogEvents() || !b.event(ev) {
				return
			}
			b.mu.Lock()
			b.processed += ev.FrameCount()
			b.signal()
			b.mu.Unlock()
		}
	}
}

// turn/completed can precede visibility in thread/read. Retry only the read,
// within the original I/O deadline, and never accept a different session or tail.
func (b *binding) completedTail(turn, status string) driver.Span {
	ctx, cancel := ioctx()
	defer cancel()
	for _, delay := range []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return driver.Span{}
			case <-b.done:
				return driver.Span{}
			case <-time.After(delay):
			}
		}
		s, err := b.d.load(ctx, b.c, b.src.Key, b.cwd)
		if errors.Is(err, driver.ErrHistory) {
			continue
		}
		if err != nil || s.header.SessionID != b.sessionID {
			return driver.Span{}
		}
		if s.projection.LastTurn() == turn && string(s.projection.Outcome(turn)) == status {
			if tail := s.projection.Tip(); tail.Through != "" {
				return tail
			}
		}
	}
	return driver.Span{}
}

func (b *binding) event(ev rpc.Event) bool {
	if ev.Request != nil {
		return b.request(ev)
	}
	// App-server also publishes process-wide notifications (for example,
	// remoteControl/status/changed has a string status, not a thread status).
	// Only interpret payloads for methods consumed by this binding.
	switch ev.Method {
	case "thread/name/updated":
		var p struct{ ThreadID, ThreadName string }
		if native.DecodeUnique(context.Background(), ev.Params, &p) != nil || p.ThreadID != b.src.Key.ID {
			return true
		}
		name := driver.DisplayTitle(p.ThreadName, "").Name
		if name == "" || name == b.name {
			return true
		}
		b.name = name
		b.d.titles.Forget(b.src.Key)
		return b.publish(driver.Event{Kind: driver.NameUpdated, Text: name})
	case "serverRequest/resolved", "thread/status/changed", "thread/tokenUsage/updated",
		"turn/started", "turn/completed", "item/started", "item/completed",
		"item/agentMessage/delta", "item/commandExecution/outputDelta", "item/fileChange/outputDelta",
		"item/fileChange/patchUpdated", "model/rerouted", "error":
	default:
		return true
	}
	var p notification
	if native.DecodeUnique(context.Background(), ev.Params, &p) != nil {
		return false
	}
	// A PTY on any thread in this server can outlive its foreground turn.
	// Observe its exact lifetime even when we must not project the event.
	if (ev.Method == "item/started" || ev.Method == "item/completed") &&
		p.Item.Type == "commandExecution" && valid(p.ThreadID) && valid(p.TurnID) && valid(p.Item.ID) {
		key := [3]string{p.ThreadID, p.TurnID, p.Item.ID}
		b.mu.Lock()
		if ev.Method == "item/started" {
			if _, done, _ := native.ToolStatus(p.Item.Status); !done {
				if _, exists := b.commands[key]; !exists {
					if len(b.commands) >= maxTrackedCommands {
						b.commandsOverflow = true
					} else {
						maputil.Put(&b.commands, key, true)
					}
				}
			}
		} else {
			delete(b.commands, key)
			if len(b.commands) == 0 {
				b.commands = nil
			}
		}
		b.mu.Unlock()
	}
	if p.ThreadID != b.src.Key.ID {
		return true
	}
	if ev.Method == "serverRequest/resolved" {
		return b.resolved(p.RequestID)
	}
	if ev.Method == "thread/status/changed" {
		return p.Status.Type != "systemError"
	}
	if p.TurnID != "" && p.Turn.ID != "" && p.TurnID != p.Turn.ID || p.ItemID != "" && p.Item.ID != "" && p.ItemID != p.Item.ID {
		return false
	}
	turn := p.TurnID
	if ev.Method == "turn/started" || ev.Method == "turn/completed" {
		turn = p.Turn.ID
	}
	if !valid(turn) {
		return true
	}
	b.mu.Lock()
	compact := b.compact
	if ev.Method == "turn/started" && b.sending && b.ended != turn {
		if b.candidate != "" && b.candidate != turn {
			b.mu.Unlock()
			return false // two candidate turns for one receipt
		}
		b.candidate = turn
		if b.active == "" {
			b.active = turn
			b.signal()
		}
	}
	current := b.active == turn
	b.mu.Unlock()
	if !current {
		return true
	}
	id := p.ItemID
	if ev.Method == "item/started" || ev.Method == "item/completed" {
		id = p.Item.ID
	}
	cursor := ""
	if id != "" {
		var e error
		cursor, e = native.Cursor(b.src.Key, turn, id)
		if e != nil {
			return false
		}
	}
	e := driver.Event{TurnID: turn, ItemID: cursor}
	var delta string
	switch ev.Method {
	case "item/fileChange/patchUpdated":
		if cursor == "" {
			return false
		} // ambiguous current-turn scope
		prior, seen := b.items[cursor]
		if !seen || prior.done || prior.kind != "fileChange" {
			return true
		}
		if !b.setFile(turn, id, &fileScope{fileSummary(p.Changes, b.cwd)}) {
			return false
		}
		if prior.tool == "" {
			return true
		}
		prior.fileArgs, prior.fileDetails, e.Text = native.FileResult(p.Changes, "inProgress", prior.text, b.filePreviewBudget(prior))
		b.items[cursor] = prior
		e.Kind = driver.ToolUpdated
		e.Display = &driver.DisplayUpdate{ToolName: prior.tool, Arguments: prior.fileArgs, Details: prior.fileDetails}
	case "turn/started":
		e.Kind = driver.TurnStarted
	case "item/started", "item/completed":
		emit, ok := b.handleItem(ev.Method == "item/started", turn, id, cursor, compact, &p, &e)
		if !ok || !emit {
			return ok
		}
	case "item/agentMessage/delta", "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
		var emit bool
		delta, emit = b.handleDelta(ev.Method, cursor, p.Delta, &e)
		if !emit {
			return true
		}
	case "thread/tokenUsage/updated":
		if p.TokenUsage.Last.TotalTokens == nil || *p.TokenUsage.Last.TotalTokens < 0 || b.usage.stale(turn, p.TokenUsage.Total) {
			return true
		}
		e.Kind = driver.StatsUpdated
		e.Display = &driver.DisplayUpdate{ContextTokens: p.TokenUsage.Last.TotalTokens}
		if n := p.TokenUsage.Last.InputTokens; n != nil && *n >= 0 {
			e.Display.InputTokens = n
		}
		b.usage.apply(turn, p.TokenUsage.Last, p.TokenUsage.Total, e.Display)
		if n := p.TokenUsage.ModelContextWindow; n != nil && *n > 0 {
			e.Display.ContextWindow = n
		}
	case "model/rerouted":
		if !valid(p.FromModel) || !valid(p.ToModel) {
			return false
		}
		b.mu.Lock()
		if b.model != p.FromModel {
			b.mu.Unlock()
			return false
		}
		b.model = p.ToModel
		b.mu.Unlock()
		e.Kind = driver.StatsUpdated
		e.Display = &driver.DisplayUpdate{Model: p.ToModel}
	case "turn/completed":
		return b.handleTurnCompleted(turn, p.Turn.Status, compact, e)
	case "error":
		if p.WillRetry == nil {
			return false
		}
		if *p.WillRetry {
			return true
		}
		e.Kind, e.Text = driver.TurnDiagnostic, "Codex turn error"
	default:
		return true
	}
	if e.Display != nil && cursor != "" && (e.Kind == driver.MessageUpdated || e.Kind == driver.ToolUpdated || e.Kind == driver.UserUpdated) {
		v := b.items[cursor]
		d := e.Display
		images := 0
		for _, im := range d.Images {
			images += len(im.Data)
		}
		maxText := b.streamLimits.text()
		if images > 0 && len(e.Text)+images > maxText {
			// Leave large attachments to the bounded native history reader.
			d.Images, images = nil, 0
			e.Text += " [image]"
		}
		want := min(len(e.Text)+len(delta), maxText) + images + len(d.Command) + len(d.Arguments) + len(d.Details)
		size := images + v.previewWithLimit(&e, delta, b.previewSpace(e.Kind, cursor, v.size, want)-images, maxText)
		b.streamBytes += size - v.size
		v.size, v.text = size, e.Text
		b.items[cursor] = v
	}
	return b.enqueue(e, delta != "")
}

func (b *binding) handleItem(started bool, turn, id, cursor string, compact *compactTurn, p *notification, e *driver.Event) (emit, ok bool) {
	if cursor == "" {
		return false, false
	}
	prior, seen := b.items[cursor]
	if b.retired[cursor] || seen && (started || prior.done || prior.kind != p.Item.Type) {
		return false, false
	}
	if !seen {
		maxItems := b.streamLimits.items()
		if len(b.items) >= maxItems {
			b.retireCompleted("")
		}
		if len(b.items) >= maxItems || len(b.retired) >= maxTurnIDs {
			return false, false
		}
	}
	if p.Item.Type == "mcpToolCall" && b.mcp.server != "" {
		b.mu.Lock()
		if !started {
			b.mcp.end(id)
		} else if p.Item.Server == b.mcp.server && p.Item.Tool == "ask_question" && p.Item.EnvironmentID == nil &&
			p.Item.Status == "inProgress" && b.mcp.stopped != turn && len(b.mcp.calls) < 32 {
			if qs := decodeMCPQuestions(p.Item.Arguments); qs != nil {
				b.mcp.calls[id] = &mcpCall{questions: qs}
			}
		}
		b.mu.Unlock()
	}
	prior.kind = p.Item.Type
	prior.done = !started
	b.items[cursor] = prior // remember even non-displayable and completed IDs
	switch p.Item.Type {
	case "contextCompaction":
		if compact != nil && !started {
			compact.itemDone = true
		}
		return false, true
	case "userMessage":
		v, err := native.LiveUser(p.Item.Content)
		if err != nil {
			return false, true
		}
		e.Kind, e.Text, e.Display = driver.UserUpdated, v.Text, &driver.DisplayUpdate{}
		for _, im := range v.Images {
			e.Display.Images = append(e.Display.Images, driver.Image{MIMEType: im.MimeType, Data: im.Data})
		}
	case "agentMessage":
		// A completion can be the first notification for this item. Its
		// text is a full snapshot, unlike a delta or a question-only item.
		if !started && !seen && p.Item.Text == "" {
			return false, true
		}
		e.Kind, e.Text, e.Display = driver.MessageUpdated, p.Item.Text, &driver.DisplayUpdate{
			Finished: !started && p.Item.Delivery != "async" && (p.Item.Phase == "" || p.Item.Phase == "final_answer"),
		}
	case "collabAgentToolCall":
		e.Kind = driver.ToolUpdated
		e.Display = p.Item.CollabDisplay(p.Item.Tool, p.Item.Status, started)
	case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall":
		if p.Item.Type == "fileChange" {
			var scope *fileScope
			if started {
				// The displayed paths authorize a later native file request.
				// Ambiguous native evidence must not become an actionable grant.
				if _, duplicate := b.files[id]; duplicate || len(b.files) >= 32 {
					return false, false
				}
				scope = &fileScope{fileSummary(p.Item.Changes, b.cwd)}
			}
			if !b.setFile(turn, id, scope) {
				return false, false
			}
		}
		e.Kind = driver.ToolUpdated
		running, done, failed := native.ToolStatus(p.Item.Status)
		// A file completion contains its own full change list, even
		// when no start was delivered to this connection.
		if !started && !seen && p.Item.Type != "fileChange" {
			return false, true
		}
		if started && !running || !started && !done {
			return false, true
		}
		tool, validTool := native.ToolName(p.Item.Type, p.Item.Server, p.Item.Tool)
		if !validTool {
			return false, true
		}
		prior.tool = tool
		if p.Item.Type == "commandExecution" {
			prior.command = p.Item.Command
		}
		if len(prior.command) > 16384 {
			return false, false
		}
		e.Text = prior.text
		if p.Item.Type == "commandExecution" && p.Item.AggregatedOutput != nil {
			e.Text = *p.Item.AggregatedOutput
		}
		e.Display = &driver.DisplayUpdate{ToolName: prior.tool, Command: prior.command, Finished: !started, Failed: failed}
		if p.Item.Type == "fileChange" {
			prior.fileArgs, prior.fileDetails, e.Text = native.FileResult(p.Item.Changes, p.Item.Status, e.Text, b.filePreviewBudget(prior))
			e.Display.Arguments, e.Display.Details = prior.fileArgs, prior.fileDetails
		}
	default:
		return false, true
	}
	b.items[cursor] = prior
	return true, true
}

func (b *binding) handleDelta(method, cursor, rawDelta string, e *driver.Event) (string, bool) {
	prior, ok := b.items[cursor]
	if !ok || prior.done {
		return "", false
	}
	switch {
	case prior.kind == "agentMessage" && method == "item/agentMessage/delta":
		e.Kind, e.Display = driver.MessageUpdated, &driver.DisplayUpdate{}
	case prior.kind == "commandExecution" && method == "item/commandExecution/outputDelta", prior.kind == "fileChange" && method == "item/fileChange/outputDelta":
		e.Kind, e.Display = driver.ToolUpdated, &driver.DisplayUpdate{ToolName: prior.tool, Command: prior.command, Arguments: prior.fileArgs, Details: prior.fileDetails}
	default:
		return "", false
	}
	if prior.clipped || rawDelta == "" {
		return "", false
	}
	e.Text = prior.text
	return rawDelta, true
}

func (b *binding) handleTurnCompleted(turn, status string, compact *compactTurn, e driver.Event) bool {
	switch status {
	case "completed", "failed", "interrupted":
	default:
		return false
	}
	b.mu.Lock()
	b.mcp.stop(turn)
	b.ended, b.active = turn, ""
	clear(b.files)
	if len(b.commands) == 0 {
		b.commands = nil
	}
	b.signal()
	b.mu.Unlock()
	clear(b.items)
	b.retired = nil
	b.streamBytes = 0
	if tail := b.completedTail(turn, status); tail.Through != "" {
		if !b.publish(driver.Event{Kind: driver.HistoryStable, ItemID: tail.Through, HistoryFingerprint: tail.Fingerprint, TurnID: turn}) {
			return false
		}
	}
	e.Kind, e.Outcome = driver.TurnEnded, driver.TurnOutcome(status)
	if !b.publish(e) {
		return false
	}
	if compact != nil {
		switch {
		case e.Outcome != driver.TurnCompleted:
			compact.result <- errors.New("Codex compaction " + string(e.Outcome))
		case !compact.itemDone:
			compact.result <- driver.ErrDeliveryUnknown
		default:
			compact.result <- nil
		}
	}
	return true
}

const (
	// Bound native identity checks independently from the much larger
	// previews. Cursors are fixed-size digests, scoped to this turn.
	maxTurnIDs         = 65536
	maxStreamItems     = 1024
	maxTrackedCommands = 1024
	maxStreamText      = 1 << 20
	truncated          = "\n[output truncated]"
	// Even when the turn is full, each tracked row can still show a marker
	// and its final status without exceeding the actor's 4 MiB limit.
	streamBudget = (4 << 20) - maxStreamItems*len(truncated)
)

type streamLimits struct {
	maxItems int
	maxText  int
	totalCap int
}

func (l streamLimits) items() int {
	if l.maxItems > 0 {
		return l.maxItems
	}
	return maxStreamItems
}

func (l streamLimits) text() int {
	if l.maxText > 0 {
		return l.maxText
	}
	return maxStreamText
}

func (l streamLimits) total() int {
	if l.totalCap > 0 {
		return l.totalCap
	}
	return 4 << 20
}

func (l streamLimits) budget() int {
	return l.total() - l.items()*len(truncated)
}

func (b *binding) retireCompleted(keep string) {
	for id, item := range b.items {
		if item.done && id != keep {
			maputil.Put(&b.retired, id, true)
			delete(b.items, id)
			b.streamBytes -= item.size
		}
	}
}

// Return the room for one item's preview, releasing other copies only when
// it needs want bytes. Completed previews were already delivered. A long
// burst of tools must not hide a steer or the next reply either, so those
// may also displace the largest previews still running: keep the identity
// and accept a final replacement, but never append across a missing suffix.
// The actor budgets its own preview window; native history and approval
// scope are independent of these disposable copies.
func (b *binding) previewSpace(kind driver.EventKind, cursor string, previous, want int) int {
	budget := b.streamLimits.budget()
	available := func() int { return budget - b.streamBytes + previous }
	if available() >= want {
		return available()
	}
	b.retireCompleted(cursor)
	for kind != driver.ToolUpdated && available() < want {
		largest, size := "", len(truncated)
		for id, item := range b.items {
			if id != cursor && item.size > size {
				largest, size = id, item.size
			}
		}
		if largest == "" {
			break
		}
		item := b.items[largest]
		b.streamBytes -= item.size - len(truncated)
		item.clip()
		item.size, item.text = len(truncated), truncated
		b.items[largest] = item
	}
	return available()
}

func (v *streamItem) clip() {
	v.buffer, v.clipped = nil, true
	v.command, v.fileArgs, v.fileDetails = "", nil, nil
}

func (v *streamItem) preview(e *driver.Event, delta string, remaining int) int {
	return v.previewWithLimit(e, delta, remaining, maxStreamText)
}

func (v *streamItem) previewWithLimit(e *driver.Event, delta string, remaining, maxText int) int {
	d := e.Display
	meta := len(d.Command) + len(d.Arguments) + len(d.Details)
	limit := min(maxText, remaining-meta)
	if size := len(e.Text) + len(delta); size <= limit {
		if delta == "" || e.Text == "" {
			v.buffer = nil // Full replacement or first delta, already a complete string.
			e.Text += delta
		} else {
			if v.buffer == nil {
				v.buffer = new(strings.Builder)
				v.buffer.Grow(min(limit, max(size, 4096)))
				v.buffer.WriteString(e.Text)
			}
			v.buffer.WriteString(delta)
			e.Text = v.buffer.String()
		}
		return meta + size
	}
	if limit < len(truncated) {
		// Never cut JSON or a command in half. Approval scope is independent
		// of these display-only fields.
		d.Command, d.Arguments, d.Details = "", nil, nil
		v.clip()
		e.Text = truncated
		return len(e.Text)
	}
	v.buffer, v.clipped = nil, true
	// Copy only a valid prefix; do not retain the backing string of a
	// multi-megabyte frame, or append later deltas after a missing suffix.
	n := limit - len(truncated)
	if n < len(e.Text) {
		delta, e.Text = e.Text, ""
	}
	n -= len(e.Text)
	for n > 0 && !utf8.RuneStart(delta[n]) {
		n--
	}
	e.Text = e.Text + delta[:n] + truncated
	return meta + len(e.Text)
}
