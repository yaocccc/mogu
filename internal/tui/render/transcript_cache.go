package render

import (
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/maputil"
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
	items    []transcriptItemKey
	doc      Document
	markdown map[markdownKey]markdownBody
	turn     []turnItem
}

type markdownKey struct {
	text string
	markdownLayout
}

type markdownLayout struct {
	width         int
	preserveLines bool
}

// Copy RawMessages to strings so in-place updates cannot mutate saved keys.
// Include presentation fields, but only the count of immutable saved images:
// links resolve current bytes by item ID/index, so never copy/hash base64 here.
// Status, result metadata and message ordinals also
// affect tool rendering and navigation, even when the visible text is unchanged.
type transcriptItemKey struct {
	// Display trees are immutable on publication, including across LayoutSnapshot.
	display                                                        *view.ToolDisplay
	displaySecond                                                  int64
	id, role, text, thinking, toolID, toolName, arguments, details string
	toolHint                                                       string
	toolSummary, running, failed, hasResult                        bool
	estimatedTokens, messageIndex, imageCount                      int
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
		args, details := it.LayoutJSONKeys(prev.arguments, prev.details)
		key := transcriptItemKey{
			id: it.ID, role: it.Role, text: it.Text, thinking: it.Thinking, toolID: it.ToolID, toolName: it.ToolName,
			toolSummary: it.ToolSummary, toolHint: it.ToolHint,
			arguments: args, details: details, running: it.Running, failed: it.Error, hasResult: it.HasResult,
			estimatedTokens: it.EstimatedTokens, messageIndex: it.MessageIndex, imageCount: len(it.Images), hasCompaction: it.Compaction != nil,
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
		if opts.ProjectMessages && HasMessageDetail(*it) {
			key.display = it.Display
			if blocksLive(it.Display.Detail) {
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
		if HiddenItem(it, opts.ShowThinking) && !(opts.ProjectMessages && HasMessageDetail(*it)) {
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
	return c.transcript(items, theme, opts, false, nil)
}

func (c *TranscriptCache) sameLayout(theme config.Theme, opts Options) bool {
	return c.theme == theme && c.opts.Width == opts.Width &&
		c.opts.ProjectMessages == opts.ProjectMessages && c.opts.AssistantTitle == opts.AssistantTitle &&
		c.opts.ShowThinking == opts.ShowThinking && c.opts.ExpandTools == opts.ExpandTools
}

func (c *TranscriptCache) transcript(items []view.Item, theme config.Theme, opts Options, sameFolds bool, prose *markdownPrefix) Document {
	if opts.Width <= 0 {
		*c = TranscriptCache{}
		return Document{}
	}
	items = visibleItems(items, &opts)
	previousFolds := c.opts.Expanded
	foldsChanged := !sameFolds && !maps.Equal(previousFolds, opts.Expanded)
	if !c.sameLayout(theme, opts) {
		c.sections = nil
	}
	c.theme, c.opts = theme, opts
	if foldsChanged {
		c.opts.Expanded = maps.Clone(opts.Expanded)
	} else {
		c.opts.Expanded = previousFolds
	}
	c.opts.AssistantStats = nil // Immutable values are snapshotted in the item keys.
	var cold map[markdownKey]*coldMarkdown
	if len(c.sections) == 0 && len(items) >= 128 {
		cold = prepareColdMarkdown(items, opts.Width, theme)
	}
	var doc Document
	doc, c.sections = assemble(items, opts.MessageCount, c.sections, func(chunk []view.Item, section cachedSection) cachedSection {
		keys, itemsChanged := itemKeys(chunk, opts, section.items)
		if itemsChanged || (foldsChanged && sectionFoldsChanged(section, previousFolds, opts.Expanded)) {
			var used map[markdownKey]markdownBody
			compact := assistantRole(chunk[0].Role) && !minimalStyle(theme) && opts.Width >= 8
			cachedMarkdown := func(body string, width int, theme config.Theme, preserveLines bool) markdownBody {
				key := markdownKey{body, markdownLayout{width, preserveLines}}
				if rows, ok := used[key]; ok {
					return rows
				}
				measure := compactRows
				m, ok := section.markdown[key]
				if !ok || (!compact && m.compactWidth != 0) {
					if prepared := cold[key]; prepared != nil {
						m = prepared.rows
					} else {
						r := markdownRenderer{width: width, theme: theme, preserveLines: preserveLines}
						if prose != nil && !preserveLines && body == chunk[len(chunk)-1].Text {
							r.prefix = prose
							measure = prose.compact
						}
						m = r.render(body).withTargets(body, !preserveLines)
					}
				}
				if compact && m.compactWidth == 0 && len(m.rows) > 1 {
					// Cold results and previous cache snapshots are immutable.
					m.rows = slices.Clone(m.rows)
					m.compactWidth = measure(m.rows[:len(m.rows)-1]) + 4
				}
				maputil.Put(&used, key, m)
				return m
			}
			var turn *turnCache
			if assistantRole(chunk[0].Role) && (len(chunk) > 1 || opts.ShowThinking && chunk[0].Thinking != "") {
				turn = &turnCache{
					old: section.turn, next: make([]turnItem, len(chunk)),
					before: section.items, after: keys,
					folds: previousFolds, foldsChanged: foldsChanged,
				}
			}
			section.doc = renderSection(chunk, theme, opts, cachedMarkdown, turn)
			section.turn = nil
			if turn != nil {
				section.turn = turn.next
			}
			section.items, section.markdown = keys, used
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
	for _, link := range doc.ImageLinks {
		link.Row += lines
		out.ImageLinks = append(out.ImageLinks, link)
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

type coldMarkdown struct {
	key  markdownKey
	rows markdownBody
}

// Format independent Markdown bodies before assembling a large cold document.
// Only the pure user/assistant Markdown stage runs concurrently; tool layouts,
// section caches, frames, metadata, hitboxes and final row order stay serial.
func prepareColdMarkdown(items []view.Item, width int, theme config.Theme) map[markdownKey]*coldMarkdown {
	lookup := make(map[markdownKey]*coldMarkdown)
	var work []*coldMarkdown
	width = messageArea(width, theme) // The transcript's own layout width.
	user := markdownLayout{userBodyWidth(userBubbleWidth(width), theme), true}
	assistant := markdownLayout{assistantInner(width, theme), false}
	for i := range items {
		item := &items[i]
		if item.Role != "user" && item.Role != "assistant" {
			continue
		}
		key := markdownKey{item.Text, Variant(item.Role == "user", user, assistant)}
		// Don't multiply the peak memory of huge individual replies. They
		// still go through the normal serial path with no truncation.
		if key.text == "" || len(key.text) > 64<<10 || lookup[key] != nil {
			continue
		}
		d := &coldMarkdown{key: key}
		lookup[key] = d
		work = append(work, d)
	}
	workers := min(4, runtime.GOMAXPROCS(0), len(work))
	var group sync.WaitGroup
	for i := range workers {
		group.Go(func() {
			// Renderer instances own mutable parser state. Never share one
			// between workers or retain it across documents/themes.
			prompt := markdownRenderer{width: user.width, theme: theme, preserveLines: true}
			reply := markdownRenderer{width: assistant.width, theme: theme}
			for j := i; j < len(work); j += workers {
				d := work[j]
				r := Variant(d.key.preserveLines, &prompt, &reply)
				d.rows = r.render(d.key.text).withTargets(d.key.text, !r.preserveLines)
			}
		})
	}
	group.Wait()
	return lookup
}

// LiveTranscript owns one tab's navigation slices. Unlike a TranscriptCache it
// must not be copied: callers may retain DocumentRows (e.g. a selection), but
// must give back the same document for the next update.
type LiveTranscript struct {
	history, tail TranscriptCache
	start         int
	prefix        Document
	prose         markdownPrefix
}

// Update takes the number of unchanged input items guaranteed by consecutive
// patches. Pass zero after any other edit, including a fold or stats change.
func (s *LiveTranscript) Update(doc *Document, items []view.Item, theme config.Theme, opts Options, unchanged int) {
	// Only a non-assistant boundary can seal a bubble. Include even hidden
	// thinking in the tail: a later delta may make it visible.
	start := len(items)
	for start > 0 && assistantRole(items[start-1].Role) {
		start--
	}
	if opts.displaySecond == 0 {
		opts.displaySecond = time.Now().Unix()
	}
	reuse := start > 0 && start == s.start && unchanged >= start && s.history.sameLayout(theme, opts) &&
		(s.prefix.LiveSecond == 0 || s.prefix.LiveSecond == opts.displaySecond)
	if !reuse {
		history := opts
		history.MessageCount = 0 // Count only ordinals belonging to the prefix.
		history.ShowToolActivity = false
		s.prefix = s.history.Transcript(items[:start], theme, history)
		s.start = start
	} else {
		// Reclaim only the tab's flat hit regions, never cached sections or
		// published row indexes. Clear references to superseded tool output.
		s.prefix.Blocks = keepPrefix(doc.Blocks, len(s.prefix.Blocks))
		s.prefix.messageTargets = keepPrefix(doc.messageTargets, len(s.prefix.messageTargets))
		s.prefix.ImageLinks = keepPrefix(doc.ImageLinks, len(s.prefix.ImageLinks))
	}
	opts.MessageCount = max(opts.MessageCount, s.prefix.MessageCount)
	var prose *markdownPrefix
	if start < len(items) && items[len(items)-1].Role == "assistant" {
		prose = &s.prose
	}
	if prose == nil || !s.tail.sameLayout(theme, opts) {
		s.prose = markdownPrefix{}
	}
	tail := s.tail.transcript(items[start:], theme, opts, reuse, prose)
	if s.prefix.index == nil {
		*doc = tail
		return
	}
	*doc = s.prefix
	doc.MessageCount = tail.MessageCount
	if tail.index != nil {
		lines := doc.LineCount()
		idx := &rowIndex{prefix: doc.index.parts, bytes: doc.ByteLen()}
		idx.append(tail.DocumentRows, lines)
		doc.DocumentRows = DocumentRows{idx}
		doc.appendMetadata(tail, lines)
	}
}

func keepPrefix[T any](items []T, n int) []T {
	clear(items[n:])
	if n == 0 {
		return nil
	}
	return items[:n]
}
