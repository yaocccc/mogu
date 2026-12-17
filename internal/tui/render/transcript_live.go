package render

import (
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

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
	for start > 0 && assistantItem(items[start-1]) {
		start--
	}
	reuse := start > 0 && start == s.start && unchanged >= start && s.history.sameLayout(theme, opts)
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
