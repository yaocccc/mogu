package render

import (
	"runtime"
	"sync"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

type coldMarkdown struct {
	key  markdownKey
	rows markdownBody
}

// Format independent Markdown bodies before assembling a large cold document.
// Only the pure user/assistant Markdown stage runs concurrently; tool providers,
// section caches, frames, metadata, hitboxes and final row order stay serial.
func prepareColdMarkdown(items []view.Item, width int, theme config.Theme) map[markdownKey]*coldMarkdown {
	lookup := make(map[markdownKey]*coldMarkdown)
	var work []*coldMarkdown
	width = messageArea(width, theme) // The transcript's own layout width.
	for _, item := range items {
		var w int
		switch item.Role {
		case "user":
			w = userBodyWidth(userBubbleWidth(width), theme)
		case "assistant":
			w = assistantInner(width, theme)
		default:
			continue
		}
		key := markdownKey{item.Text, markdownLayout{w, item.Role == "user"}}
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
			renderers := make(map[markdownLayout]*markdownRenderer, 2)
			for j := i; j < len(work); j += workers {
				d := work[j]
				w := d.key.markdownLayout
				r := renderers[w]
				if r == nil {
					r = &markdownRenderer{width: w.width, theme: theme, preserveLines: w.preserveLines}
					renderers[w] = r
				}
				d.rows = r.render(d.key.text).withTargets(d.key.text)
			}
		})
	}
	group.Wait()
	return lookup
}
