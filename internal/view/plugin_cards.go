package view

// PluginSpan is display data, never markup. Non-empty spans concatenate
// to the plain text fallback; clients can ignore unfamiliar styling.
type PluginSpan struct {
	Text      string `json:"text"`
	Tone      string `json:"tone,omitempty"` // default, muted, dim, accent, success, warning, danger
	Bold      bool   `json:"bold,omitempty"`
	Italic    bool   `json:"italic,omitempty"`
	Underline bool   `json:"underline,omitempty"`
	Strike    bool   `json:"strike,omitempty"`
	Code      bool   `json:"code,omitempty"`
}

// PluginCard presents a plugin panel with text or display blocks.
type PluginCard struct {
	Blocks []DisplayBlock `json:"blocks,omitempty"`
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Text   string         `json:"text"`
	Spans  []PluginSpan   `json:"spans,omitempty"`
}

// PluginFooter is the sidebar's compact group of meters and hover detail.
// TitleZh overrides Title for Chinese clients when present.
type PluginFooter struct {
	Variant string               `json:"variant,omitempty"` // compact (default) or minimal
	Popover string               `json:"popover,omitempty"` // hover (default), click or none
	Title   string               `json:"title"`
	TitleZh string               `json:"titleZh,omitempty"`
	Meters  []PluginMeter        `json:"meters"`
	Details []PluginFooterDetail `json:"details,omitempty"`
}

// PluginFooterDetail is a secondary row in a footer popover.
// Spans decorate Value only.
type PluginFooterDetail struct {
	Label   string       `json:"label"`
	Value   string       `json:"value"`
	Spans   []PluginSpan `json:"spans,omitempty"`
	Tone    string       `json:"tone,omitempty"`
	ResetAt int64        `json:"resetAt,omitempty"` // optional countdown target, Unix ms
}

type PluginMeter struct {
	Label   string  `json:"label"`
	Short   string  `json:"short,omitempty"`
	Logo    string  `json:"logo,omitempty"`
	Percent float64 `json:"percent"`           // 0..100
	Tone    string  `json:"tone,omitempty"`    // empty (neutral), warning, danger
	ResetAt int64   `json:"resetAt,omitempty"` // optional countdown target, Unix ms
}
