package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
)

// Reading and deferred work are independent. An explicit cursor takes
// precedence over an unbounded request refresh.
type historyRead struct {
	reading bool
	next    string
	tail    bool
}

// routeHistory owns verified history cursors and authenticated fork
// boundaries for one session actor.
type routeHistory struct {
	tail        string
	stableN     int
	partial     bool              // settled display includes stopped output absent from native history
	forkEntries map[string]string // stable user item -> authenticated native cursor
	forkPrefix  driver.Span
	history     historyRead
}

func (r historyRead) active() bool { return r.reading }

func (r *historyRead) queue(through string) {
	if through != "" || r.next == "" {
		r.next, r.tail = through, through == ""
	}
}

// Losing the cursor's authority doesn't retire the outstanding callback.
func (r *historyRead) cancelNext() { r.next, r.tail = "", false }

func (r *historyRead) takeNext() string {
	next := r.next
	r.next = ""
	return next
}

// Install a verified branch before the actor's first publication.
func (h *handle) installRouteHistory(span session.ProjectedSpan) {
	h.state.Items = span.Items
	h.deferredItems = span.DeferredItems
	h.state.NativeName, h.state.Model, h.state.Thinking = span.Name, span.Model, span.Thinking
	h.routes.stableN, h.routes.partial = len(span.Items), false
	h.routes.recordForkCursors(span)
	h.restoreQuiet(span.Items)
	h.routes.tail = span.History.Through
	h.routeContext = span.RouteContext
	h.state.Stats = span.Stats
	h.state.MessageCount = span.MessageCount
}

// The grant belongs to the displayed native owner, never a selected route.
func (h *handle) wholeRecordedRoute(key driver.NativeKey) bool {
	return backend.ProjectionFor(key.Kind).RecordedContext && h.nativeRef.Key == key &&
		h.availability == "available" && !h.routes.mutating()
}

func (h *handle) routePreparation(key driver.NativeKey) session.SnapshotPreparation {
	if h.wholeRecordedRoute(key) {
		return session.WholeRoutePreparation(key, h.routeContext).WithDeferLargeItems(maxHistoryBytes)
	}
	return session.TimelinePreparation().WithDeferLargeItems(maxHistoryBytes)
}

type projectedReader interface {
	ReadProjectedSpan(context.Context, driver.NativeKey, driver.Span, session.SnapshotPreparation) (session.ProjectedSpan, error)
}

// Prefer a driver's display projection; Record.Text is a disclosure-safe subset,
// not a transcript (it deliberately excludes tool output, reasoning and images).
func readRouteSpan(ctx context.Context, d driver.Driver, key driver.NativeKey, span driver.Span, prep session.SnapshotPreparation) (session.ProjectedSpan, error) {
	if r, ok := d.(projectedReader); ok {
		row, err := r.ReadProjectedSpan(ctx, key, span, prep)
		if err != nil {
			return session.ProjectedSpan{}, err
		}
		if row.Err != nil || len(row.ItemEntries) != len(row.Items) || row.History.Fingerprint == "" ||
			span.Through != "" && row.History.Through != span.Through || span.Fingerprint != "" && row.History.Fingerprint != span.Fingerprint {
			return session.ProjectedSpan{}, driver.ErrHistory
		}
		row.RouteContext = row.RoutePrefix()
		return row, nil
	}
	hist, err := d.ReadHistory(ctx, key, span)
	p := session.ProjectedSpan{History: hist, MessageCount: len(hist.Records)}
	for n, r := range hist.Records {
		p.Items = append(p.Items, session.Item{ID: r.ID, Role: r.Role, Text: r.Text, MessageIndex: n + 1})
		p.ItemEntries = append(p.ItemEntries, r.ID)
	}
	return p, err
}

// A separate metadata process may still see the version before the writer's
// HistoryStable event. Retry the same bounded read, never an unbounded tail.
func readPreparedStableSpan(ctx context.Context, d driver.Driver, key driver.NativeKey, span driver.Span, prep session.SnapshotPreparation) (session.ProjectedSpan, error) {
	data, err := readRouteSpan(ctx, d, key, span, prep)
	// Replayed tool results do not prove the new reply has been persisted.
	retryable := errors.Is(err, driver.ErrHistory) ||
		(err == nil && span.Through == "" && data.History.Through == span.After)
	if !retryable || !backend.ProjectionFor(key.Kind).EventualHistory {
		return data, err
	}
	select {
	case <-ctx.Done():
		return session.ProjectedSpan{}, ctx.Err()
	case <-time.After(100 * time.Millisecond):
		return readRouteSpan(ctx, d, key, span, prep)
	}
}

// A native start, a skipped frame during a run, or either compaction edge
// invalidates the estimate. Compaction can occur outside a run.
// Neither settlement nor idle authenticates the resulting branch. Keep the
// prefix for verification, but fence out reads queued before this event.
func (h *handle) observeRouteHistory(ev driver.Event) {
	r := &h.routes
	if ev.Source.Key != h.nativeRef.Key || !backend.ProjectionFor(ev.Source.Key.Kind).RecordedContext {
		return
	}
	if ev.Kind == driver.TurnDiagnostic && !r.unkeyedStarted && len(r.turns) == 0 {
		return
	}
	h.pendingHistorySeq = ev.Seq
	h.routeContext = h.routeContext.WithoutRecorded()
	r.history.cancelNext()
}

// A turn ACK may arrive before persistence. Never manufacture a transcript
// row from an input or an ACK: show the bounded native range only if it can be
// read back. An explicit history-stable notification may retry a missed read.
func (h *handle) readRouteThrough(through string) {
	if through == "" {
		return
	}
	h.readRouteHistory(through)
}

func (h *handle) readRouteTail() {
	h.readRouteHistory("")
}

func (h *handle) drainTailHistory() {
	r := &h.routes
	if r.history.tail && !r.inFlight() && !r.history.active() {
		r.history.tail = false
		h.readRouteTail()
	}
}

func (h *handle) readRouteHistory(through string) {
	if h.routes.mutating() {
		return
	}
	w := h.routes.writer
	if w == nil || (through != "" && through == h.routes.tail) {
		return
	}
	key := w.Source().Key
	// A private draft cannot prepare a whole branch yet. Advancing its
	// timeline now would consume the cursor without verifying the context.
	if h.routes.history.active() || through == "" && h.routes.inFlight() ||
		h.creation != nil && h.creation.key == key && backend.ProjectionFor(key.Kind).RecordedContext {
		h.routes.history.queue(through)
		return
	}
	// A failed or pending append must hide the estimate, not discard
	// the verified prefix needed by a later HistoryStable notification.
	prefix := h.routeContext.WithoutRecorded()
	h.routeContext = prefix
	prep := h.routePreparation(key)
	i, ok := h.s.backends.Lookup(h.nativeRef.Instance)
	if !ok || i.Driver == nil {
		return
	}
	after, pending := h.routes.tail, h.pendingHistorySeq
	h.routes.history.reading = true
	h.goWithTimeout(h.s.ctx, 5*time.Second, func(ctx context.Context) {
		span := driver.Span{After: after, Through: through}
		data, e := readPreparedStableSpan(ctx, i.Driver, key, span, prep)
		_, rich := i.Driver.(projectedReader)
		h.post(func() {
			h.routes.history.reading = false
			current := h.pendingHistorySeq == pending
			sameOwner := current && h.routes.writer == w && !h.routes.releasing(w) && !h.routes.mutating() &&
				h.routes.epoch == w.Source().Epoch && h.routes.tail == after
			if through != "" {
				if sameOwner && e == nil && data.History.Through == through {
					records := data.History.Records
					publicTip := len(records) > 0 && records[len(records)-1].ID == through
					// An extension or checkpoint can follow the reply.
					// Only advance the display cursor on the same verified owner;
					// never synthesize a public record or ACK from that cursor.
					if publicTip || h.routeContext == prefix && h.nativeRef.Instance == i.ID &&
						h.wholeRecordedRoute(key) && prep.VerifiedNonMessageLeaf(key, data) {
						h.applyRouteHistory(data, rich)
					}
				}
			} else if sameOwner {
				if h.routes.inFlight() {
					h.routes.history.queue("")
				} else if e == nil && (data.History.Through != "" && data.History.Through != after || len(data.UpdatedItems) > 0) {
					h.applyRouteHistory(data, rich)
				}
			}
			if next := h.routes.history.takeNext(); next != "" && (!current || next != through) {
				h.readRouteThrough(next)
			} else {
				h.drainTailHistory()
			}
		})
	})
}

// Compare complete ordered blocks in the retained window. Eviction leaves
// an absolute ordinal gap, not a new origin for the next history read.
func (l *routeLive) livePrefix(data session.ProjectedSpan, stable int) (int, bool) {
	f := l.frame
	if data.MessageCount > f.MessageCount {
		return 0, false
	}
	gap := max(0, f.WindowStart-1, l.parts[0].base-stable)
	for _, v := range f.Items {
		if v.MessageIndex > 0 {
			gap = max(gap, v.MessageIndex-1)
			break
		}
	}
	first := 0
	for first < len(data.Items) && data.Items[first].MessageIndex > 0 && data.Items[first].MessageIndex <= gap {
		first++
	}
	n := len(data.Items) - first
	if n == 0 {
		return first, data.MessageCount <= gap
	}
	if n > len(f.Items) {
		return 0, false
	}
	for i, item := range data.Items[first:] {
		if item.MessageIndex <= 0 || item.MessageIndex > data.MessageCount || !sameLiveBlock(f.Items[i], item) {
			return 0, false
		}
	}
	for _, v := range f.Items[n:] {
		if v.MessageIndex > 0 && v.MessageIndex <= data.MessageCount {
			return 0, false
		}
	}
	return first, true
}

func sameLiveBlock(v, item session.Item) bool {
	// Presentation hints, like live aliases, are not part of native history.
	v.ID, v.Running, v.OperationID = item.ID, item.Running, item.OperationID
	return v.Text == item.Text && v.Thinking == item.Thinking && sameNonText(&v, &item)
}

// A retry can leave failed previews between the user and the final reply.
// At its verified leaf, require the entire last fragment to match the history
// suffix before discounting those previews. A user alone is not evidence.
func retryReplyCovered(data session.ProjectedSpan, part []session.Item, end int) bool {
	first := len(data.Items) - len(part)
	if first < 0 || len(part) == 0 {
		return false
	}
	last := part[len(part)-1]
	if last.Role != "assistant" || last.MessageIndex != end {
		return false
	}
	for i, v := range part {
		v.MessageIndex -= end - data.MessageCount
		if v.MessageIndex <= 0 || !sameLiveBlock(v, data.Items[first+i]) {
			return false
		}
	}
	return true
}

// Reserve native IDs before adopting aliases. An earlier alias must yield
// even when the colliding native cursor arrives in a later read.
func (l *routeLive) reserveNative(prefix, native []session.Item) {
	for _, item := range native {
		id := item.ID
		if original := l.native[id]; original != "" {
			for i := range prefix {
				if prefix[i].ID == id {
					prefix[i].ID = original
					break
				}
			}
		}
		l.native[id] = ""
		if item.ToolID != "" {
			l.tools[item.ToolID] = true
		}
	}
}

// Request streams may omit prompts and truncate or revise their answers.
// Match the submitted prompt in native order, not a text suffix or a leaf
// from a different turn. This is display coverage only, never a receipt.
func (l *routeLive) requestCoverage(items []session.Item) (covered int, gaps map[int][]session.Item) {
	rows := l.frame.Items
	i := 0
	for j := range l.parts {
		p := &l.parts[j]
		part := rows[:p.rows]
		rows = rows[p.rows:]
		if len(part) == 0 {
			continue
		}
		if !p.promptSeen {
			// An image-only prompt can have a display placeholder instead of
			// the original empty text. Prefer the supplied prompt digest.
			if part[0].Role == "user" && p.prompt == [32]byte{} {
				p.prompt = sha256.Sum256([]byte(part[0].Text))
			}
			for i < len(items) && (items[i].Role != "user" || sha256.Sum256([]byte(items[i].Text)) != p.prompt) {
				i++
			}
			if i == len(items) {
				break
			}
			p.promptSeen = true
			if part[0].Role == "user" {
				covered = part[0].MessageIndex
			}
			i++
		}
		answered := false
		for i < len(items) && items[i].Role != "user" {
			answered = answered || items[i].Role == "assistant" && items[i].Text != ""
			i++
		}
		if !answered {
			if i == len(items) {
				break // prompt alone: leave the live preview in place
			}
			// A subsequent prompt seals the gap. Keep the stopped preview
			// before it, without adding a native record or a fork cursor.
			for _, v := range part {
				if v.Role == "assistant" && v.Text != "" {
					maputil.Put(&gaps, i, append(gaps[i], v))
				}
			}
		}
		covered = part[len(part)-1].MessageIndex
	}
	return covered, gaps
}

// A matching settled leaf covers through that execution, including transient
// retry fragments, but never a later run. An interrupted reply may have only
// persisted its user message; leave the stopped remainder on display.
func (l *routeLive) reconcile(data session.ProjectedSpan, stable int, items []session.Item) {
	if data.MessageCount == 0 {
		return
	}
	if l.frame == nil {
		// A read can finish between the start and its first frame. It
		// precedes this frame; it has not confirmed any of its messages.
		if len(l.parts) != 0 {
			l.current().base += data.MessageCount
		}
		return
	}
	f := l.frame
	count := 0
	if first, match := l.livePrefix(data, stable); match {
		count = data.MessageCount
		// Only published, completely matched replies may retain an alias.
		// Fork cursors and tool identities always belong to history.
		for i := first; l.shown && i < len(items); i++ {
			item := &items[i]
			id := f.Items[i-first].ID
			if _, reserved := l.native[id]; !reserved && item.Role == "assistant" && item.ToolID == "" && id != "" {
				l.native[id] = item.ID
				item.ID = id
			}
		}
	}
	start := 0
	for i, p := range l.parts {
		if p.through == "" || p.through != data.History.Through {
			start += p.rows
			continue
		}
		// Match verified user rows independently of missing live blocks.
		for k := range items {
			if v := &items[k]; v.Role == "user" && v.OperationID == "" {
				if key := data.UserEchoes[v.ID]; key != "" {
					v.OperationID = l.reportOperation(i, key)
				}
			}
		}
		end := f.MessageCount
		if i+1 < len(l.parts) {
			end = max(0, l.parts[i+1].base-stable)
		}
		retry := i > 0 && l.parts[i-1].through == ""
		if !p.interrupted || data.MessageCount >= end ||
			count == 0 && retry && retryReplyCovered(data, f.Items[start:start+p.rows], end) {
			count = end
		}
		break
	}
	l.rebase(count, data.MessageCount)
}

// Rebase remaining absolute ranges after a correction or unrelated history.
func (l *routeLive) rebase(count, added int) {
	f := l.frame
	out := &driver.LiveFrame{MessageCount: f.MessageCount - count}
	if f.WindowStart > 0 {
		out.WindowStart = max(1, f.WindowStart-count)
	}
	clear(l.ids)
	rows := f.Items
	for i := range l.parts {
		p := &l.parts[i]
		p.base += added - count
		part := rows[:p.rows]
		rows = rows[p.rows:]
		p.rows, p.bytes = 0, len(p.title)+len(p.turn)
		for _, v := range part {
			l.appendItem(out, p, v, -count)
		}
		if p.rows == 0 {
			p.title, p.bytes = "", len(p.turn)
		}
	}
	l.limit(out)
}

func (h *handle) reconcileLive(data session.ProjectedSpan, prefix, items []session.Item) {
	r := &h.routes
	l := &r.live
	if pending := r.stream.live; pending != nil {
		l = &pending.routeLive
	}
	l.reserveNative(prefix, items)
	if l.shown {
		l.reconcile(data, h.state.MessageCount, items)
		r.live = *l
	} else {
		// The pending projection is not evidence that an ID was published.
		r.live.reconcile(data, h.state.MessageCount, items)
		l.reconcile(data, h.state.MessageCount, items)
	}
}

func (h *handle) applyRouteHistory(data session.ProjectedSpan, rich bool) {
	n := h.routes.stableN
	previous := h.routes.live.frame
	live := h.routes.stream.live != nil || h.routes.live.native != nil
	if n > len(h.state.Items) || live && data.History.Through != "" && data.History.Through == h.routes.tail && len(data.UpdatedItems) == 0 {
		return
	}
	items := make([]session.Item, 0, len(h.state.Items)+len(data.Items))
	items = append(items, h.state.Items[:n]...)
	var late []session.Item
	for _, upd := range data.UpdatedItems {
		if upd.ID == "" || upd.Role != "tool" || upd.ToolID == "" {
			continue
		}
		i := slices.IndexFunc(items, func(it session.Item) bool { return it.ID == upd.ID })
		if i < 0 {
			late = append(late, upd)
		} else if items[i].Role == "tool" && items[i].ToolID == upd.ToolID {
			session.ApplyToolUpdate(&items[i], upd)
		}
	}
	if len(late) > 0 {
		// A tool can first appear after the last read but before the next
		// message. Include it in normal live reconciliation, without a cursor.
		data.Items = append(late, data.Items...)
		data.ItemEntries = append(make([]string, len(late)), data.ItemEntries...)
	}
	confirmed := make(map[string]bool, len(data.Items))
	for _, v := range data.Items {
		if v.ID == "" || confirmed[v.ID] {
			return
		}
		confirmed[v.ID] = true
	}
	s := &h.routes.stream
	request := s.op != "" && s.ended() && s.live != nil && s.live.shown && s.live.frame != nil
	var gaps map[int][]session.Item
	if request {
		var covered int
		covered, gaps = s.live.requestCoverage(data.Items)
		s.live.reserveNative(items, data.Items)
		s.live.rebase(covered, data.MessageCount+len(gaps))
		h.routes.live = s.live.routeLive
	}
	for i, v := range data.Items {
		if v.Role == "user" {
			v.OperationID = h.routes.users.byID[v.ID]
		}
		if gap := gaps[i]; len(gap) != 0 {
			h.routes.partial = true
			for _, stopped := range gap {
				stopped.MessageIndex = v.MessageIndex + h.state.MessageCount
				items = append(items, stopped)
			}
			h.state.MessageCount++
		}
		if v.MessageIndex > 0 {
			v.MessageIndex += h.state.MessageCount
		}
		items = append(items, v)
	}
	if !request && rich && live {
		h.reconcileLive(data, items[:n], items[n:])
	}
	h.routes.recordForkCursors(data)
	h.rememberQuiet(items[n:])
	h.routes.stableN = len(items)
	if f := h.routes.live.frame; previous != nil && f != nil && f.WindowStart > 1 {
		// A partial read replaces only the messages it covers. Keep the
		// rest of the displayed prefix in front of the still-changing tail.
		covered := previous.MessageCount - f.MessageCount
		for _, v := range h.state.Items[n:] {
			if v.MessageIndex == 0 || v.MessageIndex >= h.state.MessageCount+previous.WindowStart {
				break
			}
			if v.MessageIndex > h.state.MessageCount+covered && !confirmed[v.ID] && !h.routes.live.tools[v.ToolID] {
				v.MessageIndex += data.MessageCount - covered
				items = append(items, v)
			}
		}
	}
	if !rich && !request && h.routes.live.frame == nil {
		for _, item := range h.state.Items[n:] {
			if !confirmed[item.ID] {
				items = append(items, item)
			}
		}
	}
	h.routes.tail = data.History.Through
	if h.wholeRecordedRoute(h.nativeRef.Key) {
		h.routeContext = data.RouteContext
		if h.routeContext != nil {
			h.pendingHistorySeq = 0
		}
	}
	h.state.Items = items
	if len(data.DeferredItems) > 0 {
		if h.deferredItems == nil {
			h.deferredItems = maps.Clone(data.DeferredItems)
		} else {
			maps.Copy(h.deferredItems, data.DeferredItems)
		}
	}
	h.state.MessageCount += data.MessageCount
	if h.routes.live.frame != nil {
		h.replaceLiveTail(false, nil)
	} else if rich {
		h.replayDisplay()
	}
	h.publish()
}
