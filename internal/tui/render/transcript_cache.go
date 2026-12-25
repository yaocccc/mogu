package render

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// TranscriptCache belongs to one tab. Its published sections (including their
// documents, keys and Markdown rows) are immutable: a value copy may seed a
// concurrent layout job. Transcript only updates the receiving cache. It retains
// only the latest document's sections, not every version of streaming output.
// Completed bubbles reuse their layout; a changing assistant bubble additionally
// reuses measured thinking, tool and Markdown parts before recomputing its frame.
type TranscriptCache struct {
	theme    config.Theme
	opts     Options
	sections []cachedSection
}

type cachedSection struct {
	items []transcriptItemKey
	doc   Document
	turn  []turnItem
}

// Copy RawMessages to strings so in-place updates cannot mutate saved keys.
// Include presentation fields; status, result metadata and message ordinals
// also affect tool rendering and navigation, even when the visible text is
// unchanged.
type transcriptItemKey struct {
	// Display trees are immutable on publication.
	display                                                        *view.ToolDisplay
	displaySecond                                                  int64
	id, role, text, thinking, toolID, toolName, arguments, details string
	toolHint                                                       string
	toolSummary, running, failed, hasResult                        bool
	estimatedTokens, messageIndex                                  int
	compaction                                                     view.CompactionMetrics
	hasCompaction                                                  bool
	assistantStats                                                 string
	activityStart, toolViews                                       bool
}

func itemKeys(items []view.Item, opts Options, old []transcriptItemKey) ([]transcriptItemKey, bool) {
	var next []transcriptItemKey
	if len(old) != len(items) {
		next = make([]transcriptItemKey, len(items))
	}
	activeID, hasActivity := strings.CutPrefix(opts.activityGroup, "tool-group:")
	for i := range items {
		it := &items[i]
		var prev transcriptItemKey
		if i < len(old) {
			prev = old[i]
		}
		args, details := prev.arguments, prev.details
		if string(it.Arguments) != args {
			args = string(it.Arguments)
		}
		if string(it.Details) != details {
			details = string(it.Details)
		}
		key := transcriptItemKey{
			id: it.ID, role: it.Role, text: it.Text, thinking: it.Thinking, toolID: it.ToolID, toolName: it.ToolName,
			toolSummary: it.ToolSummary, toolHint: it.ToolHint,
			arguments: args, details: details, running: it.Running, failed: it.Error, hasResult: it.HasResult,
			estimatedTokens: it.EstimatedTokens, messageIndex: it.MessageIndex, hasCompaction: it.Compaction != nil,
			// Both are local to a bubble: do not flush history when the latest
			// tool's live preview or a completed turn's stats change.
			assistantStats: opts.AssistantStats[it.ID], activityStart: hasActivity && it.ID == activeID && IsTool(it.Role),
		}
		if IsTool(it.Role) {
			key.display = it.Display
			key.toolViews = opts.ToolViews
			if displayLive(it.Display) {
				key.displaySecond = opts.displaySecond
			}
		}
		if it.Compaction != nil {
			key.compaction = *it.Compaction
		}
		if next == nil && key != prev {
			next = slices.Clone(old)
		}
		if next != nil {
			next[i] = key
		}
	}
	if next == nil {
		return old, false
	}
	return next, true
}

// HiddenItem reports records that count as messages but cannot split tool runs.
func HiddenItem(it *view.Item, thinking bool) bool {
	return !it.Error && (it.Role == "thinking" && (!thinking || strings.TrimSpace(it.Text) == "") ||
		it.Role == "assistant" && strings.TrimSpace(it.Text) == "" && (!thinking || strings.TrimSpace(it.Thinking) == ""))
}

func visibleItems(items []view.Item, opts *Options) []view.Item {
	if opts.displaySecond == 0 {
		opts.displaySecond = time.Now().Unix()
	}
	var visible []view.Item
	for i := range items {
		it := &items[i]
		opts.MessageCount = max(opts.MessageCount, it.MessageIndex)
		if HiddenItem(it, opts.ShowThinking) {
			if visible == nil {
				visible = append(make([]view.Item, 0, len(items)), items[:i]...)
			}
		} else if visible != nil {
			visible = append(visible, *it)
		}
	}
	if visible == nil {
		visible = items
	}
	opts.activityGroup = toolActivityGroup(visible, *opts)
	return visible
}

func assistantRole(role string) bool {
	return role == "assistant" || IsTool(role) || role == "thinking"
}

// A fold override addresses a rendered block, including tool-group headers and
// nested extension blocks. Hidden children pick up their current overrides when
// a parent opens. Compare presence too: an explicit false can suppress a live
// preview's per-child default. Both maps are immutable during this layout.
func sectionFoldsChanged(section cachedSection, before, after map[string]bool) bool {
	for _, t := range section.doc.messageTargets {
		if t.foldID != "" && before[t.foldID] != after[t.foldID] {
			return true
		}
	}
	hiddenCalls := false
	for _, b := range section.doc.Blocks {
		old, had := before[b.ID]
		next, has := after[b.ID]
		if old != next || had != has {
			return true
		}
		hiddenCalls = hiddenCalls || b.Role == "toolEarlier" && !b.Expanded
	}
	// A newly pinned call can reappear outside the recent window without
	// having had a hit target in the previous document.
	if hiddenCalls {
		for _, it := range section.items {
			if IsTool(it.role) && before[it.id] != after[it.id] {
				return true
			}
		}
	}
	return false
}

// Transcript is output-equivalent to the uncached Transcript function. Width,
// theme and global presentation changes invalidate the cache. Per-ID fold
// changes invalidate only their section. MessageCount is metadata.
func (c *TranscriptCache) Transcript(items []view.Item, theme config.Theme, opts Options) Document {
	if opts.Width <= 0 {
		*c = TranscriptCache{}
		return Document{}
	}
	items = visibleItems(items, &opts)
	previousFolds := c.opts.Expanded
	foldsChanged := !maps.Equal(previousFolds, opts.Expanded)
	if c.theme != theme || c.opts.Width != opts.Width ||
		c.opts.AssistantTitle != opts.AssistantTitle ||
		c.opts.ShowThinking != opts.ShowThinking || c.opts.ExpandTools != opts.ExpandTools {
		c.sections = nil
	}
	c.theme, c.opts = theme, opts
	if foldsChanged {
		c.opts.Expanded = maps.Clone(opts.Expanded)
	} else {
		c.opts.Expanded = previousFolds
	}
	c.opts.AssistantStats = nil // Immutable values are snapshotted in the item keys.
	md := func(source string, width int, theme config.Theme, keep bool) markdownBody {
		return markdown(source, width, theme, keep).withTargets(source)
	}
	var doc Document
	doc, c.sections = assemble(items, opts.MessageCount, c.sections, func(chunk []view.Item, section cachedSection) cachedSection {
		keys, itemsChanged := itemKeys(chunk, opts, section.items)
		if itemsChanged || (foldsChanged && sectionFoldsChanged(section, previousFolds, opts.Expanded)) {
			var turn *turnCache
			if assistantRole(chunk[0].Role) && (len(chunk) > 1 || opts.ShowThinking && chunk[0].Thinking != "") {
				turn = &turnCache{
					old: section.turn, next: make([]turnItem, len(chunk)),
					before: section.items, after: keys,
					folds: previousFolds, foldsChanged: foldsChanged,
				}
			}
			section.doc = renderSection(chunk, theme, opts, md, turn)
			section.turn = nil
			if turn != nil {
				section.turn = turn.next
			}
			section.items = keys
		}
		return section
	})
	return doc
}

// Cached and uncached transcripts share section boundaries and offset all
// hit regions, links and metadata through this one assembly path.
func assemble(items []view.Item, count int, previous []cachedSection, render func([]view.Item, cachedSection) cachedSection) (Document, []cachedSection) {
	next := make([]cachedSection, 0, len(previous))
	// A prepended page can shift every section and extend the first
	// assistant bubble. Align by ID, then let itemKeys verify each match.
	prefix := 0
	if len(previous) > 0 {
		first := previous[0].items[0].id
		prefix = slices.IndexFunc(items, func(it view.Item) bool { return it.ID == first })
	}
	blockCount := 0
	for len(items) > 0 {
		n := 1
		if assistantRole(items[0].Role) {
			for n < len(items) && assistantRole(items[n].Role) {
				n++
			}
		}
		var old cachedSection
		if prefix < n && len(previous) > 0 {
			old, previous = previous[0], previous[1:]
		}
		prefix = max(0, prefix-n)
		section := render(items[:n], old)
		next = append(next, section)
		blockCount += len(section.doc.Blocks)
		items = items[n:]
	}

	// Allocate the exact block budget even when a long group is folded.
	out := Document{MessageCount: count, Blocks: slices.Grow([]Block(nil), blockCount)}
	idx := &rowIndex{parts: make([]rowPart, 0, len(next))}
	lines := 0
	for _, section := range next {
		doc := section.doc
		if doc.ByteLen() == 0 && len(doc.Blocks) == 0 {
			continue
		}
		idx.append(doc.DocumentRows, lines)
		out.appendMetadata(doc, lines)
		lines += doc.LineCount()
	}
	if lines > 0 {
		out.DocumentRows = DocumentRows{idx}
	}
	return out, next
}

func (out *Document) appendMetadata(doc Document, lines int) {
	out.LiveSecond = max(out.LiveSecond, doc.LiveSecond)
	out.messageTargets = appendMessageTargets(out.messageTargets, doc.messageTargets, lines, 0)
	for _, row := range doc.ActivityRows {
		out.ActivityRows = append(out.ActivityRows, row+lines)
	}
	out.Blocks = appendBlocks(out.Blocks, doc.Blocks, lines)
}

func appendBlocks(dst, src []Block, offset int) []Block {
	for _, b := range src {
		b.Start += offset
		b.End += offset
		dst = append(dst, b)
	}
	return dst
}
