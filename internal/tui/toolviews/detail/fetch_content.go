// Ported from pi-goui internal/extensions/toolrender/detail/fetch_content.go.

package detail

import "github.com/yaocccc/mogu/internal/view"

// fetchContent preserves readable/raw/answer outputs exactly as received. A
// source may be stored remotely rather than included in this result.
func (v *Renderer) FetchContent(item view.Item, args, details map[string]any) {
	v.webState(item, v.L("Fetch"))
	if _, ok := details["urls"]; ok {
		v.Field(details, "urls", v.L("Sources"))
	} else if urls, ok := args["urls"]; ok {
		v.Heading(v.L("Sources"))
		v.Value(urls, "")
	} else if url, ok := args["url"]; ok {
		v.Heading(v.L("Source"))
		v.Value(url, "")
	}
	for _, f := range [][2]string{{"title", "Title"}, {"mode", "Mode"}, {"urlCount", "Sources"}, {"successful", "Succeeded"}, {"responseId", "Content ID"}, {"mimeType", "Media type"}, {"status", "HTTP status"}, {"totalChars", "Characters"}, {"totalBytes", "Bytes"}, {"shownBytes", "Shown bytes"}, {"totalLines", "Lines"}, {"shownLines", "Shown lines"}, {"imageCount", "Images"}} {
		v.webMeta(details, f[0], f[1])
	}
	v.webTruncation(details)
	if item.Text != "" {
		v.Heading(v.L("Content"))
		v.Line(item.Text, v.Theme.Text)
	}
}
