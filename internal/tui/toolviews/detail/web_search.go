// Ported from pi-goui internal/extensions/toolrender/detail/web_search.go.

package detail

import (
	"fmt"

	"github.com/yaocccc/mogu/internal/view"
)

// webSearch uses Details from buildSearchReturn, not structuredContent (which
// is not projected into view.Item). The provider's full text stays intact.
func (v *Renderer) WebSearch(item view.Item, args, details map[string]any) {
	v.webState(item, v.L("Search"))
	v.webInputs(args, details, "queries", "query", v.L("Queries"), v.L("Query"))
	v.webMeta(details, [][2]string{
		{"queryCount", v.L("Queries")}, {"successfulQueries", v.L("Succeeded")}, {"totalResults", v.L("Results")},
		{"searchId", v.L("Search ID")}, {"fetchId", v.L("Content ID")},
	})
	v.Field(details, "queryProviders", v.L("Providers by query"))
	v.WebEntries(details, "curatedQueries", "Curated queries", "query", "")
	v.webTruncation(details)
	v.Output(item.Text)
}

// Ported from pi-goui internal/extensions/toolrender/detail/fetch_content.go.

// fetchContent preserves readable/raw/answer outputs exactly as received. A
// source may be stored remotely rather than included in this result.
func (v *Renderer) FetchContent(item view.Item, args, details map[string]any) {
	v.webState(item, v.L("Fetch"))
	v.webInputs(args, details, "urls", "url", v.L("Sources"), v.L("Source"))
	v.webMeta(details, [][2]string{
		{"title", v.L("Title")}, {"mode", v.L("Mode")}, {"urlCount", v.L("Sources")},
		{"successful", v.L("Succeeded")}, {"responseId", v.L("Content ID")}, {"mimeType", v.L("Media type")},
		{"status", v.L("HTTP status")}, {"totalChars", v.L("Characters")}, {"totalBytes", v.L("Bytes")},
		{"shownBytes", v.L("Shown bytes")}, {"totalLines", v.L("Lines")}, {"shownLines", v.L("Shown lines")},
		{"imageCount", v.L("Images")},
	})
	v.webContent(details, item.Text, v.L("Content"))
}

// Ported from pi-goui internal/extensions/toolrender/detail/get_search_content.go.

// getSearchContent displays stored-result paging/find metadata. Offset zero,
// nextOffset null and unknown future fields must not disappear.
func (v *Renderer) GetSearchContent(item view.Item, args, details map[string]any) {
	v.webState(item, v.L("Stored content"))
	if _, ok := details["responseId"]; !ok {
		if id, exists := args["responseId"]; exists {
			v.Line(v.L("Response ID")+": "+v.Scalar(id), v.Theme.Muted)
		}
	}
	v.webMeta(details, [][2]string{
		{"responseId", v.L("Response ID")}, {"type", v.L("Kind")}, {"title", v.L("Title")},
		{"url", v.L("Source")}, {"query", v.L("Query")}, {"resultCount", v.L("Results")},
		{"contentLength", v.L("Stored characters")}, {"offset", v.L("Offset")}, {"limit", v.L("Page limit")},
		{"nextOffset", v.L("Next offset")}, {"findMode", v.L("Match mode")},
	})
	v.webArgument(args, "findText", v.L("Find passages"))
	v.webContent(details, item.Text, v.L("Excerpt"))
}

// Ported from pi-goui internal/extensions/toolrender/detail/source_check.go.

// sourceCheck follows the ResearchArtifact embedded in Details by the web
// extension. It never invents a verdict from source counts or search success.
func (v *Renderer) SourceCheck(item view.Item, args, details map[string]any) {
	v.webState(item, v.L("Source check"))
	v.webArgument(args, "claim", v.L("Claim"))
	v.webMeta(details, [][2]string{{"responseId", v.L("Research ID")}, {"sourceCount", v.L("Sources")}, {"passageCount", v.L("Passages")}, {"searchCount", v.L("Searches")}})
	if artifact, ok := details["artifact"].(map[string]any); ok {
		artifact = copyMap(artifact)
		v.webMeta(artifact, [][2]string{{"id", v.L("Artifact ID")}, {"query", v.L("Research query")}, {"provider", v.L("Provider")}})
		v.WebEntries(artifact, "claims", "Assessments", "claim", "")
		v.Field(artifact, "summary", v.L("Summary"))
		v.WebEntries(artifact, "sources", "Sources", "title", "url")
		v.WebEntries(artifact, "passages", "Cited passages", "passage_id", "source_url")
		v.Field(artifact, "errors", v.L("Research errors"))
		if len(artifact) > 0 {
			v.Heading(v.L("Artifact metadata"))
			v.Value(artifact, "")
		}
		delete(details, "artifact")
	}
	// The prose can contain guidance and citations absent from the artifact.
	// Do not drop it merely because an artifact was rendered.
	v.Output(item.Text)
}

// Prefer recorded request details over input previews. Fall back from a
// batch request to a single query or URL only when the plural key is absent.
func (v *Renderer) webInputs(args, details map[string]any, plural, single, all, one string) {
	if _, ok := details[plural]; ok {
		v.Field(details, plural, all)
	} else if !v.webArgument(args, plural, all) {
		v.webArgument(args, single, one)
	}
}

func (v *Renderer) webArgument(args map[string]any, key, label string) bool {
	value, ok := args[key]
	if ok {
		v.Heading(label)
		v.Value(value, "")
	}
	return ok
}

// Shared web presentation primitives deliberately leave unrecognized fields in
// the caller-owned map for Render's lossless Details fallback.
func (v *Renderer) webState(item view.Item, label string) {
	color, state := v.Theme.Muted, "waiting"
	if item.Running {
		color, state = v.Theme.Warning, "running"
	} else if item.HasResult {
		state = "returned" // Partial failures do not imply successful results.
	}
	v.Line(label+" · "+StatusLabel(v.Theme, state), color)
}

func (v *Renderer) webMeta(m map[string]any, fields [][2]string) {
	for _, f := range fields {
		key, label := f[0], f[1]
		value, ok := m[key]
		if !ok {
			continue
		}
		switch value.(type) {
		case map[string]any, []any:
			v.Field(m, key, label)
		default:
			v.Line(label+": "+v.Scalar(value), v.Theme.Muted)
			delete(m, key)
		}
	}
}

func (v *Renderer) webContent(details map[string]any, text, label string) {
	v.webTruncation(details)
	if text != "" {
		v.Heading(label)
		v.Line(text, v.Theme.Text)
	}
}

func (v *Renderer) webTruncation(m map[string]any) {
	if truncated, ok := m["truncated"].(bool); ok {
		if truncated {
			v.Line(v.L("Upstream output truncated · retrieve stored content for more"), v.Theme.Warning)
		} else {
			v.Line(v.L("Upstream output complete"), v.Theme.Muted)
		}
		delete(m, "truncated")
	}
	v.webMeta(m, [][2]string{{"originalChars", v.L("Original characters")}, {"returnedChars", v.L("Returned characters")}, {"omittedChars", v.L("Omitted characters")}})
}

// Only copies nested objects; decoding and displaying never modifies the
// session's input maps. Unfamiliar array members retain their original values.
func (v *Renderer) WebEntries(m map[string]any, key, label, titleKey, urlKey string) {
	entries, ok := m[key].([]any)
	if !ok {
		v.Field(m, key, v.L(label))
		return
	}
	v.Heading(v.L(label))
	if len(entries) == 0 {
		v.Value(entries, "")
	}
	for i, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			v.Value(raw, "")
			continue
		}
		entry = copyMap(entry)
		v.Line(fmt.Sprintf("─ %d", i+1), v.Theme.Muted)
		if title, ok := entry[titleKey].(string); ok {
			v.Line(title, v.Theme.Text)
			delete(entry, titleKey)
		}
		if url, ok := entry[urlKey].(string); ok && urlKey != "" {
			v.Line(url, v.Theme.Accent)
			delete(entry, urlKey)
		}
		if len(entry) > 0 {
			v.Value(entry, "")
		}
	}
	delete(m, key)
}
