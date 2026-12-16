package daemon

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Latest bounded typed updates, never raw envelopes, transfer prefixes or a
// durable transcript. Notifications can run ahead of both the correlated ACK
// and installation of the independently verified handoff projection.
type routeStream struct {
	questions      []driver.Questions
	fingerprint    string
	through        string
	ended          bool
	endReplayed    bool
	source         driver.Source
	turn           string
	rows           []driver.Event
	bytes          int
	model          string
	tokens, window *int
	input, output  *int
	modelCalls     int
	outputChars    int
}

// Start only after a correlated acceptance. Steers share the original
// turn's clock. The actor owns the same working line as the Pi projection.
func (h *handle) beginRouteWork(turn string) {
	w := h.routes.writer
	if w == nil || w.Source().Key.Kind != "codex" || turn == "" || len(h.routes.turns[turn]) != 1 {
		return
	}
	// Codex accepts effort with turn/start but has no Pi-style thinking
	// change event. A later selection applies only to the next submission.
	h.state.Thinking = h.routes.activeThinking
	h.routes.questions = nil
	h.working.Reset()
	h.working.Active, h.working.Present = true, true
	h.working.Started, h.working.Turn = time.Now(), 1
}

func (h *handle) endRouteWork() {
	if w := h.routes.writer; w != nil && w.Source().Key.Kind == "codex" && h.working.Active {
		h.working.Active = false
		h.working.Ended = time.Now()
	}
}

func displayBytes(e driver.Event) int {
	n := len(e.Text) + len(e.Display.Command) + len(e.Display.Arguments) + len(e.Display.Details)
	for _, im := range e.Display.Images {
		n += len(im.Data)
	}
	return n
}

func (h *handle) displayUpdate(w *execution.Session, e driver.Event) {
	if e.TurnID == "" || w.Source() != e.Source || h.routes.writer != w {
		return
	}
	if !h.hasDisplayTurn(e.Source, e.TurnID) && h.routes.sending == nil {
		// A native ACK can precede a successful receipt write. Buffer only
		// that turn; trackAccepted still grants display after the retry.
		d := h.routes.acceptedDebt
		if e.Source.Key.Kind != "codex" || d == nil || d.waiting || d.lost || d.writer != w ||
			d.epoch != h.routes.epoch || d.epoch != e.Source.Epoch || d.key != e.Source.Key ||
			d.receipt.State != driver.Accepted || d.receipt.TurnID != e.TurnID {
			return
		}
	}
	s := &h.routes.stream
	if s.turn != e.TurnID || s.source != e.Source {
		*s = routeStream{source: e.Source, turn: e.TurnID}
	}
	d := e.Display
	switch e.Kind {
	case driver.StatsUpdated:
		if d.Model != "" {
			s.model = d.Model
		}
		if d.ContextTokens != nil {
			s.tokens, s.window = d.ContextTokens, d.ContextWindow
		}
		if d.InputTokens != nil {
			s.input = d.InputTokens
		}
		if d.OutputTokens != nil {
			s.output = d.OutputTokens
		}
		s.modelCalls = max(s.modelCalls, d.ModelCalls)
	case driver.UserUpdated, driver.MessageUpdated, driver.ToolUpdated:
		if e.ItemID == "" || e.Kind == driver.ToolUpdated && d.ToolName == "" {
			return
		}
		i := slices.IndexFunc(s.rows, func(prior driver.Event) bool { return e.ItemID == prior.ItemID })
		cost := displayBytes(e)
		if i >= 0 {
			if e.Kind != s.rows[i].Kind {
				return
			}
			cost -= displayBytes(s.rows[i])
		}
		// A question has its own limits and remains actionable even when
		// there is no room for its accompanying transcript row.
		if e.Kind == driver.MessageUpdated && len(d.Questions) > 0 && len(s.questions) < 16 {
			s.questions = append(s.questions, d.Questions)
		}
		if s.bytes+cost > 4<<20 || i < 0 && len(s.rows) >= 256 {
			if len(s.questions) > 0 && h.canDisplay() {
				h.flushQuestions()
				h.publish()
			}
			return
		}
		// Before native usage arrives, estimate only visible assistant text.
		// Count the added suffix on deltas and replace the old contribution
		// when a final message corrects a streamed preview.
		if e.Source.Key.Kind == "codex" && e.Kind == driver.MessageUpdated && s.output == nil {
			var old string
			if i >= 0 {
				old = s.rows[i].Text
			}
			if added, ok := strings.CutPrefix(e.Text, old); ok {
				s.outputChars += utf8.RuneCountInString(added)
			} else {
				s.outputChars += utf8.RuneCountInString(e.Text) - utf8.RuneCountInString(old)
			}
		}
		s.bytes += cost
		if i < 0 {
			s.rows = append(s.rows, e)
		} else {
			s.rows[i] = e
		}
	default:
		return
	}
	if h.canDisplay() {
		h.flushQuestions()
		if e.Kind == driver.StatsUpdated || e.Kind == driver.MessageUpdated {
			h.streamStats()
		}
		var unchanged []session.Item
		if e.Kind != driver.StatsUpdated {
			unchanged = h.streamItem(e)
		}
		h.publishAfter(unchanged)
	}
}

func (h *handle) hasDisplayTurn(src driver.Source, turn string) bool {
	if src.Key.Kind == "pi" {
		return h.routes.unkeyedStarted && len(h.routes.turns[""]) > 0
	}
	return len(h.routes.turns[turn]) > 0
}
func (h *handle) canDisplay() bool {
	s := &h.routes.stream
	return h.ownsDisplay() && h.hasDisplayTurn(s.source, s.turn)
}
func (h *handle) ownsDisplay() bool {
	s := &h.routes.stream
	if s.turn == "" || h.routes.writer == nil || s.source != h.routes.writer.Source() || s.source.Epoch != h.routes.epoch || h.routes.transition.Load() {
		return false
	}
	// Only loadTimeline can grant a current segment ID. An accepted but
	// unverified handoff instead installs a gap with no display grant.
	return !h.segmented() || h.routes.displayKey == s.source.Key && h.routes.displaySegment != ""
}

// A fast turn can settle before its submit reply or verified segment is
// installed. Drop provisional rows immediately, but retain the counters until
// the same source and turn pass the normal display gate in replayDisplay.
func (h *handle) finishDisplay(ev driver.Event) {
	s := &h.routes.stream
	if s.turn != ev.TurnID || s.source != ev.Source {
		return
	}
	if (s.tokens != nil || len(s.questions) > 0) && s.source.Key.Kind == "codex" {
		// The ACK can also fall between HistoryStable and TurnEnded. Keep
		// both edges on the deferred path once either has been buffered.
		deferred := !h.canDisplay() || s.through != "" || s.ended
		switch ev.Kind {
		case driver.HistoryStable:
			s.fingerprint, s.through = ev.HistoryFingerprint, ev.ItemID
		case driver.TurnEnded:
			s.ended = true
		}
		if deferred {
			s.rows, s.bytes = nil, 0
			h.replayDisplay()
			return
		}
		h.streamStats()
	}
	*s = routeStream{}
}

func (h *handle) replayDisplay() {
	if !h.ownsDisplay() {
		return
	}
	s := &h.routes.stream
	if h.hasDisplayTurn(s.source, s.turn) {
		h.flushQuestions()
		h.streamStats()
		for _, e := range s.rows {
			h.streamItem(e)
		}
		s.endReplayed = s.ended
	}
	// ACK and history readback can arrive in either order. Settlement may
	// already have removed the accepted turn when its projection arrives.
	if s.endReplayed && s.through != "" && h.displayThrough(s.through) {
		*s = routeStream{}
	}
}

func (h *handle) displayThrough(through string) bool {
	if !h.segmented() {
		return h.routes.tail == through
	}
	// A provisional item can share the native ID but has no message index.
	items := h.state.Items
	if len(items) == 0 {
		return false
	}
	last := items[len(items)-1]
	return last.MessageIndex > 0 && last.ID == timelineID(h.routes.displaySegment, "item", through)
}

func (h *handle) streamStats() {
	s := &h.routes.stream
	if s.source.Key.Kind == "codex" && h.working.Active {
		// Replaying the buffered stream must not count any call twice.
		h.working.Turn = max(1, s.modelCalls)
		if s.input != nil {
			h.working.Total.Input = float64(*s.input)
		}
		if s.output != nil {
			h.working.Total.Output = float64(*s.output)
		} else {
			h.working.Total.Output = float64((s.outputChars + 3) / 4)
		}
	}
	if s.model != "" {
		h.state.Model = session.ModelInfo{ID: s.model, Name: s.model}
	}
	if s.tokens != nil {
		window := 0
		if s.window != nil {
			window = *s.window
		}
		setContextUsage(&h.state.Stats, *s.tokens, window)
		if s.fingerprint != "" {
			h.s.contexts.remember(s.source.Key, s.fingerprint, *s.tokens, window)
			s.fingerprint = ""
		}
	}
}

// Return the unchanged prefix for an immediate publish. Buffered replay
// can touch several rows and always diffs the full projection.
func (h *handle) streamItem(e driver.Event) []session.Item {
	if len(e.Display.Questions) > 0 && e.Text == "" {
		return nil
	}
	v := session.Item{ID: e.ItemID, Role: "assistant", Text: e.Text}
	if e.Kind == driver.UserUpdated {
		v.Role = "user"
		for _, im := range e.Display.Images {
			v.Images = append(v.Images, session.Image{MimeType: im.MIMEType, Data: im.Data})
		}
	}
	if e.Kind == driver.ToolUpdated {
		d := e.Display
		v.Role, v.ToolName, v.ToolID = "tool", d.ToolName, e.ItemID
		v.Arguments, v.Details = d.Arguments, d.Details
		if d.ToolName == "worker" && e.Source.Key.Kind == "codex" {
			// Codex has no Pi Worker recording to poll, even when the
			// final preview has dropped its details to fit the budget.
			v.ToolID = ""
		}
		v.Running, v.HasResult, v.Error = !d.Finished, d.Finished, d.Failed
		if d.Command != "" {
			v.Arguments, _ = json.Marshal(map[string]string{"command": d.Command})
		}
	}
	if h.segmented() {
		v.Source, v.SegmentID = h.routes.writerInstance, h.routes.displaySegment
		v.ID = timelineID(v.SegmentID, "item", v.ID)
		if v.ToolID != "" {
			v.ToolID = timelineID(v.SegmentID, "tool", v.ToolID)
		}
	}
	base := 0
	if h.segmented() && h.routes.prefix != nil {
		base = len(h.routes.prefix.items)
	}
	items := h.state.Items
	if base > len(items) {
		return nil
	}
	i := base
	for i < len(items) && items[i].ID != v.ID {
		i++
	}
	if i == len(items) {
		h.state.Items = append(items, v)
		return items
	}
	if !h.segmented() && i < h.routes.stableN {
		return nil
	}
	prev := &items[i]
	if prev.Role != v.Role || prev.SegmentID != v.SegmentID || prev.ToolID != v.ToolID {
		return nil
	}
	v.MessageIndex = prev.MessageIndex
	if v.Arguments == nil {
		v.Arguments = prev.Arguments
	}
	h.state.Items = slices.Clone(items)
	h.state.Items[i] = v
	return items[:i]
}
