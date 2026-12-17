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

const (
	streamRows  = 256
	streamBytes = 4 << 20
)

// Make space in the provisional tail. Trim several rows at a time to avoid
// resetting a paged subscriber on every new item. Prefer keeping user input
// and tools still running. Native history replaces this window at settlement.
func (h *handle) trimStream(id string, cost int, adding bool) {
	s := &h.routes.stream
	remove := 0
	if adding && len(s.rows) >= streamRows {
		remove = streamRows / 4
	}
	dropped := make(map[string]bool)
	for _, force := range []bool{false, true} {
		s.rows = slices.DeleteFunc(s.rows, func(row driver.Event) bool {
			if row.ItemID == id || remove <= 0 && s.bytes+cost <= streamBytes {
				return false
			}
			if !force && (row.Kind == driver.UserUpdated || row.Kind == driver.ToolUpdated && !row.Display.Finished) {
				return false
			}
			key := row.ItemID
			if h.segmented() {
				key = timelineID(h.routes.displaySegment, "item", key)
			}
			dropped[key] = true
			s.bytes -= displayBytes(row)
			remove--
			return true
		})
		if (!adding || len(s.rows) < streamRows) && s.bytes+cost <= streamBytes {
			break
		}
		remove = 1 // only displace protected items as needed
	}
	if !h.canDisplay() {
		return
	}
	// Never remove a verified item, even if its ID is also in a replay.
	items := h.state.Items
	base := h.routes.stableN
	if h.segmented() {
		base = h.streamBase()
	}
	for i := base; i < len(items); i++ {
		if items[i].MessageIndex != 0 || !dropped[items[i].ID] {
			continue
		}
		h.detachStreamItems(i, 0)
		tail := slices.DeleteFunc(h.state.Items[i:], func(it session.Item) bool {
			return it.MessageIndex == 0 && dropped[it.ID]
		})
		h.state.Items = h.state.Items[:i+len(tail)]
		break
	}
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
		if e.Source.Key.Kind != "codex" || !h.routes.acceptedFor(w, e.TurnID) {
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
		matches := func(prior driver.Event) bool { return e.ItemID == prior.ItemID }
		i := slices.IndexFunc(s.rows, matches)
		size := displayBytes(e)
		cost := size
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
		if s.bytes+cost > streamBytes || i < 0 && len(s.rows) >= streamRows {
			if size > streamBytes || len(d.Questions) > 0 {
				if len(s.questions) > 0 && h.canDisplay() {
					h.flushQuestions()
					h.publish()
				}
				return
			}
			h.trimStream(e.ItemID, cost, i < 0)
			if i >= 0 {
				i = slices.IndexFunc(s.rows, matches)
			}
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
		if e.Kind != driver.StatsUpdated {
			if i, v := h.streamItem(e); i >= 0 {
				h.publishStreamItem(i, v)
				return
			}
		}
		h.publish()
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
		for n, e := range s.rows {
			i, v := h.streamItem(e)
			if i < 0 {
				continue
			}
			if i == len(h.state.Items) {
				if i == cap(h.state.Items) {
					h.state.Items = slices.Grow(h.state.Items, len(s.rows)-n)
				}
				h.state.Items = append(h.state.Items, v)
				continue
			}
			prev := &h.state.Items[i]
			if prev.Text == v.Text && prev.Thinking == v.Thinking && sameNonText(prev, &v) {
				continue
			}
			h.detachStreamItems(i, len(s.rows)-n-1)
			h.state.Items[i] = v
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

func (h *handle) streamBase() int {
	if h.segmented() && h.routes.prefix != nil {
		return len(h.routes.prefix.items)
	}
	return 0
}

// New IDs must still be checked against verified history before appending.
func streamIndex(items []session.Item, id string) int {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].ID == id {
			return i
		}
	}
	return len(items)
}

// A negative index rejects the row; len(Items) appends a new one.
func (h *handle) streamItem(e driver.Event) (int, session.Item) {
	if len(e.Display.Questions) > 0 && e.Text == "" {
		return -1, session.Item{}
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
	base := h.streamBase()
	items := h.state.Items
	if base > len(items) {
		return -1, v
	}
	i := base + streamIndex(items[base:], v.ID)
	if i == len(items) {
		return i, v
	}
	if !h.segmented() && i < h.routes.stableN {
		return -1, v
	}
	prev := &items[i]
	if prev.Role != v.Role || prev.SegmentID != v.SegmentID || prev.ToolID != v.ToolID {
		return -1, v
	}
	v.MessageIndex = prev.MessageIndex
	if v.Arguments == nil {
		v.Arguments = prev.Arguments
	}
	return i, v
}

// Deferred edits need the original projection for diffItems. Once detached,
// the rest of a replay can write directly, including any new rows.
func (h *handle) detachStreamItems(i, extra int) {
	items, old := h.state.Items, h.snapshot.Items
	if i < len(old) && &items[0] == &old[0] {
		h.state.Items = make([]session.Item, len(items), len(items)+extra)
		copy(h.state.Items, items)
	}
}

func (h *handle) publishStreamItem(i int, v session.Item) {
	items, old := h.state.Items, h.snapshot.Items
	change := session.ItemChange{Unchanged: items[:i]}
	if i == len(items) {
		h.state.Items = append(items, v)
	} else if !h.snapshotShared && len(items) == len(old) && &items[0] == &old[0] {
		// Only the actor sees this projection. Preserve the changed slot
		// for the patch rather than copying the entire transcript.
		prev := items[i]
		items[i] = v
		change.Previous = &prev
	} else {
		h.detachStreamItems(i, 0)
		h.state.Items[i] = v
	}
	h.publishAfter(change)
}
