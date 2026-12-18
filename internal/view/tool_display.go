package view

// ToolDisplay is a resolved presentation, not a template. Like an item's raw
// JSON, the entire tree is immutable after publication. Summary items omit Detail.
type ToolDisplay struct {
	Plugin   string         `json:"plugin"`
	Expanded bool           `json:"expanded,omitempty"`
	Title    []PluginSpan   `json:"title,omitempty"`
	Badge    []PluginSpan   `json:"badge,omitempty"`
	Timer    *DisplayTimer  `json:"timer,omitempty"`
	Blocks   []DisplayBlock `json:"blocks,omitempty"`
	Detail   []DisplayBlock `json:"detail,omitempty"`
	// GenericDetail selects the host's tool inspector. Detail can still supply child rows.
	GenericDetail bool `json:"genericDetail,omitempty"`
}

// DisplayBlock kinds are line, field, heading, text, markdown, code, output,
// list and section. Unknown kinds may be skipped. Text is plain text except
// for the inline Markdown subset in markdown blocks.
type DisplayBlock struct {
	Kind      string         `json:"kind"`
	Label     string         `json:"label,omitempty"`
	Text      string         `json:"text,omitempty"`
	Spans     []PluginSpan   `json:"spans,omitempty"`
	Rows      []DisplayRow   `json:"rows,omitempty"`
	Blocks    []DisplayBlock `json:"blocks,omitempty"`
	Collapsed bool           `json:"collapsed,omitempty"`
	Omitted   int            `json:"omitted,omitempty"`
}

type DisplayRow struct {
	Spans []PluginSpan `json:"spans,omitempty"`
	Meta  []PluginSpan `json:"meta,omitempty"`
	// Marker is a short leading status glyph; MarkerLabel is its plain-text
	// name for tooltips and screen readers, present only with Marker.
	Marker      []PluginSpan   `json:"marker,omitempty"`
	MarkerLabel string         `json:"markerLabel,omitempty"`
	Hint        []PluginSpan   `json:"hint,omitempty"`
	Timer       *DisplayTimer  `json:"timer,omitempty"`
	Collapsed   bool           `json:"collapsed,omitempty"`
	Open        *DisplayOpen   `json:"open,omitempty"`
	Blocks      []DisplayBlock `json:"blocks,omitempty"`
}

// DisplayTimer uses daemon Unix milliseconds. Missing finish means running.
type DisplayTimer struct {
	StartedAt  int64 `json:"startedAt"`
	FinishedAt int64 `json:"finishedAt,omitempty"`
}

// DisplayOpen names a read-only child by task number within the parent tool.
// The daemon resolves the reference; no backend method or path is supplied by clients.
type DisplayOpen struct {
	Kind          string         `json:"kind"` // subsession
	Task          int            `json:"task"`
	Header        []DisplayBlock `json:"header,omitempty"`
	Intro         []DisplayBlock `json:"intro,omitempty"`
	CollapseTools bool           `json:"collapseTools,omitempty"`
}
