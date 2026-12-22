package daemon

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

type titleCache struct {
	stableBase   *view.Item
	stableN      int
	stableIdx    int
	stableText   string
	rawText      string
	defaultTitle string
}

func (h *handle) cachedDefaultTitle(text string) string {
	if text == "" {
		return "New session"
	}
	if h.titleCache.defaultTitle != "" && h.titleCache.rawText == text {
		return h.titleCache.defaultTitle
	}
	t := defaultTitle(text)
	h.titleCache.rawText, h.titleCache.defaultTitle = text, t
	return t
}

func (h *handle) stableUserTitle() (string, bool) {
	items := h.state.Items
	stable := min(h.routes.stableN, len(items))
	if stable == 0 {
		h.titleCache.stableBase, h.titleCache.stableN, h.titleCache.stableIdx, h.titleCache.stableText = nil, 0, -1, ""
		return "", false
	}
	c := &h.titleCache
	valid := c.stableBase == &items[0] && c.stableN == stable
	if valid && c.stableIdx >= 0 {
		it := &items[c.stableIdx]
		valid = it.Role == "user" && it.Text == c.stableText
	}
	if !valid {
		c.stableBase, c.stableN, c.stableIdx, c.stableText = &items[0], stable, -1, ""
		for i := range stable {
			it := &items[i]
			if it.Role == "user" && strings.TrimSpace(it.Text) != "" {
				c.stableIdx, c.stableText = i, it.Text
				break
			}
		}
	}
	if c.stableIdx >= 0 {
		return c.stableText, true
	}
	return "", false
}

func (h *handle) sessionTitle() (string, bool) {
	if strings.TrimSpace(h.state.Name) != "" {
		return h.state.Name, false
	}
	if text, ok := h.stableUserTitle(); ok {
		return h.cachedDefaultTitle(text), true
	}
	items := h.state.Items
	stable := min(h.routes.stableN, len(items))
	for i := stable; i < len(items); i++ {
		it := &items[i]
		if it.Role == "user" && strings.TrimSpace(it.Text) != "" {
			return h.cachedDefaultTitle(it.Text), false
		}
	}
	return "New session", false
}

func defaultTitle(text string) string {
	var chars [100]rune
	n := 0
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			space = n > 0
			continue
		}
		if space && n < len(chars) {
			chars[n] = ' '
			n++
			space = false
		}
		if n == len(chars) {
			chars[n-1] = '…'
			break
		}
		chars[n] = r
		n++
	}
	if n == 0 {
		return "New session"
	}
	return string(chars[:n])
}
func (h *handle) meta() proto.SessionMeta {
	s := &h.state
	turnCompact := h.routes.control.phase == controlCompact && !h.routes.control.compact.inPlace
	routeBusy := h.routes.stopping || h.routes.sending != nil || len(h.routes.turns) != 0 || turnCompact
	p := h.routes.settle
	stopped := p != nil && p.retained && !h.routes.unkeyedStarted && p.next == nil
	if stopped {
		// Only the terminated run is idle. Its receipts still fence admission.
		routeBusy = h.routes.stopping || h.routes.sending != nil || turnCompact
	}
	routeBusy = routeBusy || h.observingRun()
	status := proto.StatusIdle
	switch {
	case routeBusy:
		status = proto.StatusWorking
	case h.phase == proto.PhaseFailed:
		status = proto.StatusError
	}
	sw, intents := h.routePresentation()
	title, hasStableUser := h.sessionTitle()
	m := proto.SessionMeta{SwitchState: sw, Intents: intents,
		PendingOperations: h.routes.pending, QueuedPreviews: h.routes.queue.previews(h.snapshot.Meta.QueuedPreviews), QueuePaused: h.routes.paused,
		SessionInfo: proto.SessionInfo{SelectedRoute: h.routes.selected, SelectedThinking: h.routes.thinking, SelectionVersion: h.routes.version, ActiveRoute: h.routes.active, BindingEpoch: h.routes.epoch,
			Session: h.id, NativeID: s.ID, File: h.file, Cwd: s.Cwd, ProjectCwd: h.projectCWD,
			Hidden: h.hidden, LogicalID: h.logicalID, ParentLogicalID: h.parentID, Source: h.source, Availability: h.availability,
			Name: s.Name, Title: title, Phase: h.phase, Status: status,
			Modified: h.modified, ReadOnly: !h.presentationWriterAvailable() || !h.ownerAvailable(), Error: h.failure,
		},
		Busy: routeBusy, Compacting: turnCompact,
		Model: s.Model, Stats: s.Stats, Thinking: s.Thinking,
		Working: h.working.View(), MessageCount: s.MessageCount,
		Git: h.git, // replaced on change, never mutated
	}
	h.interaction.project(&m)
	h.routes.live.project(&m)
	if stopped && p.stopQueue != nil {
		// A post-settlement stats refresh may omit retained steering.
		m.Steering, m.FollowUp = slices.Clone(p.stopQueue.Steering), slices.Clone(p.stopQueue.FollowUp)
	}
	if f := h.routes.live.frame; f != nil && f.Title != "" && strings.TrimSpace(s.Name) == "" && !hasStableUser {
		m.Title = h.cachedDefaultTitle(f.Title)
	}
	if w := m.Working; w.Active && !w.Started.IsZero() {
		m.WorkingStartedAt = w.Started.UnixMilli()
	}
	// A failed first delivery can leave the original creator with only
	// acknowledgement rights, even while an observer retains the handle.
	if h.creation != nil && h.phase == proto.PhaseCold && h.routes.unresolved() {
		m.ReadOnly, m.Intents = true, nil
	}
	m.Actions = h.sessionActions(m)
	m.NativeDelete, m.DeleteAll = h.nativeDeleteHint(m.File)
	return m
}
func sameNonText(a, b *view.Item) bool {
	return a.DeferredBytes == b.DeferredBytes && a.ToolSummary == b.ToolSummary && a.ToolHint == b.ToolHint &&
		sameToolDisplay(a.Display, b.Display) &&
		a.Source == b.Source && a.ID == b.ID && a.Role == b.Role && a.ToolID == b.ToolID && a.ToolName == b.ToolName &&
		a.MessageIndex == b.MessageIndex && a.EstimatedTokens == b.EstimatedTokens &&
		a.Running == b.Running && a.HasResult == b.HasResult && a.Error == b.Error &&
		bytes.Equal(a.Arguments, b.Arguments) && bytes.Equal(a.Details, b.Details) && slices.Equal(a.Images, b.Images) &&
		(a.Compaction == b.Compaction || a.Compaction != nil && b.Compaction != nil && *a.Compaction == *b.Compaction)
}

func samePtr[T comparable](a, b *T) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func sameSliceStrict[T comparable](a, b []T) bool {
	return (a == nil) == (b == nil) && slices.Equal(a, b)
}

func sameBytesStrict(a, b []byte) bool {
	return (a == nil) == (b == nil) && bytes.Equal(a, b)
}

func sameMapStrict[K, V comparable](a, b map[K]V) bool {
	return (a == nil) == (b == nil) && maps.Equal(a, b)
}

func sameStats(a, b *view.Stats) bool {
	return a.UserMessages == b.UserMessages && a.AssistantMessages == b.AssistantMessages &&
		a.ToolResults == b.ToolResults && a.ToolCalls == b.ToolCalls && a.TotalMessages == b.TotalMessages &&
		a.Input == b.Input && a.Output == b.Output && a.CacheRead == b.CacheRead && a.CacheWrite == b.CacheWrite &&
		a.Total == b.Total && a.Cost == b.Cost && a.HasCost == b.HasCost && a.ContextWindow == b.ContextWindow &&
		samePtr(a.ContextTokens, b.ContextTokens) && samePtr(a.ContextPercent, b.ContextPercent)
}

func sameQuestionAnswer(a, b *view.QuestionAnswer) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return sameSliceStrict(a.Choices, b.Choices) && sameSliceStrict(a.Custom, b.Custom)
}

func sameQuestionnaire(a, b *view.Questionnaire) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil || a.Active != b.Active || a.Problem != b.Problem || a.Submit != b.Submit ||
		(a.Questions == nil) != (b.Questions == nil) || len(a.Questions) != len(b.Questions) {
		return false
	}
	for i := range a.Questions {
		qa, qb := &a.Questions[i], &b.Questions[i]
		if qa.Question != qb.Question || qa.Label != qb.Label || qa.MultiSelect != qb.MultiSelect ||
			!sameSliceStrict(qa.Options, qb.Options) || !sameQuestionAnswer(qa.Answer, qb.Answer) {
			return false
		}
	}
	return true
}

func sameDialogs(a, b []proto.Dialog) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		da, db := &a[i], &b[i]
		if da.TrustDirectory != db.TrustDirectory || da.BindingEpoch != db.BindingEpoch ||
			da.ID != db.ID || da.Method != db.Method || da.Title != db.Title || da.Message != db.Message ||
			da.Placeholder != db.Placeholder || da.Prefill != db.Prefill || da.TimeoutMS != db.TimeoutMS ||
			da.Created != db.Created || !sameSliceStrict(da.Options, db.Options) ||
			!sameQuestionnaire(da.Questionnaire, db.Questionnaire) || !sameBytesStrict(da.Raw, db.Raw) {
			return false
		}
	}
	return true
}

func sameWidgets(a, b []proto.Widget) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key || a[i].Placement != b[i].Placement || !sameSliceStrict(a[i].Lines, b[i].Lines) {
			return false
		}
	}
	return true
}

func sameExtensions(a, b []proto.ExtensionView) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key || a[i].Renderer != b[i].Renderer || a[i].Revision != b[i].Revision ||
			!sameBytesStrict(a[i].Data, b[i].Data) {
			return false
		}
	}
	return true
}

func sameSessionMeta(a, b *proto.SessionMeta) bool {
	return a.SessionInfo == b.SessionInfo && a.Actions == b.Actions &&
		a.Busy == b.Busy && a.Compacting == b.Compacting && a.QueuePaused == b.QueuePaused &&
		a.SwitchState == b.SwitchState && a.Model == b.Model && a.Thinking == b.Thinking &&
		a.Speed == b.Speed && a.Working == b.Working && a.MessageCount == b.MessageCount &&
		sameStats(&a.Stats, &b.Stats) && samePtr(a.Git, b.Git) &&
		sameSliceStrict(a.Intents, b.Intents) && sameSliceStrict(a.Steering, b.Steering) &&
		sameSliceStrict(a.FollowUp, b.FollowUp) && sameSliceStrict(a.PendingOperations, b.PendingOperations) &&
		sameMapStrict(a.QueuedPreviews, b.QueuedPreviews) && sameMapStrict(a.Statuses, b.Statuses) &&
		sameDialogs(a.Dialogs, b.Dialogs) && sameWidgets(a.Widgets, b.Widgets) && sameExtensions(a.Extensions, b.Extensions)
}

func sameToolDisplay(a, b *view.ToolDisplay) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Plugin == b.Plugin && a.Expanded == b.Expanded && a.GenericDetail == b.GenericDetail &&
		sameSliceStrict(a.Title, b.Title) && sameSliceStrict(a.Badge, b.Badge) &&
		samePtr(a.Timer, b.Timer) && sameDisplayBlocks(a.Blocks, b.Blocks) && sameDisplayBlocks(a.Detail, b.Detail)
}

func sameDisplayBlocks(a, b []view.DisplayBlock) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		ba, bb := &a[i], &b[i]
		if ba.Key != bb.Key || ba.Tone != bb.Tone || ba.ResetAt != bb.ResetAt || ba.Kind != bb.Kind ||
			ba.Label != bb.Label || ba.Text != bb.Text || ba.Collapsed != bb.Collapsed || ba.Omitted != bb.Omitted ||
			!samePtr(ba.Percent, bb.Percent) || !samePtr(ba.Action, bb.Action) ||
			!sameSliceStrict(ba.Spans, bb.Spans) || !sameStringTable(ba.Table, bb.Table) ||
			!sameDisplayTabs(ba.Tabs, bb.Tabs) || !sameDisplayRows(ba.Rows, bb.Rows) ||
			!sameDisplayBlocks(ba.Blocks, bb.Blocks) {
			return false
		}
	}
	return true
}

func sameStringTable(a, b [][]string) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameSliceStrict(a[i], b[i]) {
			return false
		}
	}
	return true
}

func sameDisplayTabs(a, b []view.DisplayTab) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key || a[i].Title != b[i].Title || !sameDisplayBlocks(a[i].Blocks, b[i].Blocks) {
			return false
		}
	}
	return true
}

func sameDisplayRows(a, b []view.DisplayRow) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		ra, rb := &a[i], &b[i]
		if ra.Key != rb.Key || ra.MarkerLabel != rb.MarkerLabel || ra.Collapsed != rb.Collapsed ||
			!samePtr(ra.Checked, rb.Checked) || !samePtr(ra.Action, rb.Action) || !samePtr(ra.Timer, rb.Timer) ||
			!sameSliceStrict(ra.Actions, rb.Actions) || !sameSliceStrict(ra.Spans, rb.Spans) ||
			!sameSliceStrict(ra.Meta, rb.Meta) || !sameSliceStrict(ra.Marker, rb.Marker) ||
			!sameSliceStrict(ra.Hint, rb.Hint) || !sameDisplayBlocks(ra.Blocks, rb.Blocks) {
			return false
		}
	}
	return true
}

// sessionProjection is owned by the session actor.
type sessionProjection struct {
	snapshot       proto.Snapshot
	snapshotShared bool
	pendingStart   int
	pendingPrev    []view.Item // original snapshot suffix when mutated in place before publish
	itemSizes      map[int]int // encoded sizes measured for window subscribers
}

// A retained snapshot pins this version until the next copy-on-write.
func (s *sessionProjection) captureSnapshot() proto.Snapshot {
	if s.pendingPrev != nil {
		snap := s.snapshot
		orig := slices.Clone(s.snapshot.Items)
		copy(orig[s.pendingStart:], s.pendingPrev)
		snap.Items = orig
		return snap
	}
	s.snapshotShared = true
	return s.snapshot
}

// prepareInPlace preserves the original suffix of snapshot.Items when the actor
// owns the only reference, avoiding a full-transcript clone on multi-row tail replays.
func (s *sessionProjection) prepareInPlace(i int, items []view.Item) bool {
	old := s.snapshot.Items
	if s.snapshotShared || len(items) == 0 || len(items) != len(old) || &items[0] != &old[0] || i < 0 || i >= len(items) {
		return false
	}
	if s.pendingPrev == nil {
		s.pendingStart = i
		s.pendingPrev = slices.Clone(items[i:])
	} else if i < s.pendingStart {
		prefix := s.pendingStart - i
		prev := make([]view.Item, prefix+len(s.pendingPrev))
		copy(prev, items[i:s.pendingStart])
		copy(prev[prefix:], s.pendingPrev)
		s.pendingStart, s.pendingPrev = i, prev
	}
	return true
}

func (s *sessionProjection) restorePending() {
	if s.pendingPrev != nil {
		copy(s.snapshot.Items[s.pendingStart:], s.pendingPrev)
		s.pendingStart, s.pendingPrev = 0, nil
	}
}

// A stream update can identify an unchanged prefix of the previous state.
// Check its identity against the last publication before skipping those items.
func (s *sessionProjection) advance(m *proto.SessionMeta, items []view.Item, change session.ItemChange, refresh bool) (proto.Patch, bool) {
	old := &s.snapshot
	p := proto.Patch{Session: m.Session, Revision: old.Revision + 1}
	if !sameSessionMeta(&old.Meta, m) {
		meta := *m
		p.Meta = &meta
	}
	next := nonNilJSONSlice(items)
	sameBase := len(next) > 0 && len(old.Items) > 0 && &old.Items[0] == &next[0]
	if !sameBase {
		s.snapshotShared = false
	}
	prevStart, prevTail := s.pendingStart, s.pendingPrev
	s.pendingStart, s.pendingPrev = 0, nil
	switch {
	case prevTail != nil && (prevStart == 0 || sameBase && len(next) >= prevStart):
		diffRange(&p, prevStart, prevTail, next)
	case prevTail != nil:
		copy(old.Items[prevStart:], prevTail)
		diffItems(&p, old.Items, next, change.Unchanged)
	case change.Previous != nil:
		diffItem(&p, len(change.Unchanged), change.Previous, next)
	default:
		diffItems(&p, old.Items, next, change.Unchanged)
	}
	if p.Items == nil && len(p.Deltas) == 0 && p.Meta == nil && !refresh {
		s.snapshot.Items = next
		return proto.Patch{}, false
	}
	s.advanceItemSizes(p, len(old.Items), next)
	s.snapshot = proto.Snapshot{Revision: p.Revision, Meta: *m, Items: next}
	return p, true
}

func diffRange(p *proto.Patch, start int, oldTail, next []view.Item) {
	common := min(len(oldTail), len(next)-start)
	for j := 0; j < common; j++ {
		diffItem(p, start+j, &oldTail[j], next)
		if p.Items != nil {
			return
		}
	}
	if common < len(oldTail) || start+common < len(next) {
		p.Items = &proto.ItemsPatch{Start: start + common, Items: next[start+common:]}
	}
}

// Both projections are immutable. Emit append-only deltas up to the
// first replacement, then share the remaining suffix with the snapshot.
func diffItems(p *proto.Patch, old, next, unchanged []view.Item) {
	common := min(len(old), len(next))
	start := 0
	if common > 0 && &old[0] == &next[0] {
		start = common
	} else if len(unchanged) > 0 && len(unchanged) <= common && &old[0] == &unchanged[0] {
		start = len(unchanged)
	}
	for i := start; i < common; i++ {
		diffItem(p, i, &old[i], next)
		if p.Items != nil {
			return
		}
	}
	if common < len(old) || common < len(next) {
		p.Items = &proto.ItemsPatch{Start: common, Items: next[common:]}
	}
}

func diffItem(p *proto.Patch, i int, a *view.Item, next []view.Item) {
	b := &next[i]
	if !sameNonText(a, b) || !strings.HasPrefix(b.Text, a.Text) || !strings.HasPrefix(b.Thinking, a.Thinking) {
		p.Items = &proto.ItemsPatch{Start: i, Items: next[i:]}
	} else if len(a.Text) != len(b.Text) || len(a.Thinking) != len(b.Thinking) {
		p.Deltas = append(p.Deltas, proto.ItemDelta{Index: i, ID: b.ID, Text: b.Text[len(a.Text):], Thinking: b.Thinking[len(a.Thinking):]})
	}
}

// nonNilJSONSlice is for wire and state-file fields that require [] instead of null.
// Preserve the original backing array for immutable projections.
func nonNilJSONSlice[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
