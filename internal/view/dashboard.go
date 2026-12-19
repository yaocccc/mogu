package view

// Dashboard is a complete, daemon-wide history summary, never a transcript.
// Revision is monotonic within one daemon lifetime. A loading or failed
// snapshot can also have a cached Window. Clients need not merge deltas.
type Dashboard struct {
	Revision     uint64            `json:"revision"`
	Window       *ActivityWindow   `json:"window,omitempty"`
	Loading      bool              `json:"loading,omitempty"`
	Failed       bool              `json:"failed,omitempty"`
	Stale        bool              `json:"stale,omitempty"`
	PluginCards  []PluginCard      `json:"pluginCards,omitempty"`
	PluginMeters []PluginMeterCard `json:"pluginMeters,omitempty"`
}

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

// PluginCard always has a plain-text fallback. Cards with Blocks omit
// legacy Actions, which replace Text with buttons or checklist rows.
type PluginCard struct {
	Blocks    []DisplayBlock `json:"blocks,omitempty"`
	ID        string         `json:"id"`
	Title     string         `json:"title"`
	Text      string         `json:"text"`
	Spans     []PluginSpan   `json:"spans,omitempty"`
	Checklist bool           `json:"checklist,omitempty"` // only checkbox rows, including an empty list (0/0)
	Actions   []PluginAction `json:"actions,omitempty"`
}

// PluginAction is presentation only. Spans decorate Text, not the button label.
type PluginAction struct {
	ID             string       `json:"id"` // opaque identifier for plugins.act
	Text           string       `json:"text"`
	Spans          []PluginSpan `json:"spans,omitempty"`
	Label          string       `json:"label"`
	Checked        *bool        `json:"checked,omitempty"`        // absent: button, false: open, true: completed
	CanUncheck     bool         `json:"canUncheck,omitempty"`     // allow clicking a completed row to reopen it, default read-only
	DeleteActionID string       `json:"deleteActionId,omitempty"` // optional separate plugins.act target for deleting this checkbox row
}

// PluginMeterCard is a Dashboard meter group. ID is "quota" for the built-in
// group or the contributing plugin ID.
type PluginMeterCard struct {
	ID      string               `json:"id"`
	Title   string               `json:"title"`
	TitleZh string               `json:"titleZh,omitempty"`
	Variant string               `json:"variant,omitempty"` // bars (default) or compact
	Popover string               `json:"popover,omitempty"` // none (default), hover or click
	Meters  []PluginMeter        `json:"meters"`
	Details []PluginFooterDetail `json:"details,omitempty"`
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

// PluginFooterDetail is a secondary row in a footer or Dashboard meter popover.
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
	Percent float64 `json:"percent"`           // 0..100
	Tone    string  `json:"tone,omitempty"`    // empty (neutral), warning, danger
	ResetAt int64   `json:"resetAt,omitempty"` // optional countdown target, Unix ms
}

const ActivityWeeks = 36
const ActivityDays = ActivityWeeks * 7

type ActivityWindow struct {
	Start      string            `json:"start"` // YYYY-MM-DD, Monday, daemon-local calendar
	TodayIndex int               `json:"todayIndex"`
	Counts     [ActivityDays]int `json:"counts"` // oldest first; cells after TodayIndex are blank
	AsOf       int64             `json:"asOf"`   // Unix milliseconds
	Zone       string            `json:"zone"`   // daemon time zone, informational
	Stats      *DashboardStats   `json:"stats,omitempty"`
}

type DashboardStats struct {
	ActivityTotals *ActivityTotals  `json:"activityTotals,omitempty"` // legacy 16-week total
	ByWeeks        []ActivityTotals `json:"byWeeks,omitempty"`        // cumulative unique totals, newest week first
	TodaySessions  int              `json:"todaySessions"`
	TodayTurns     int              `json:"todayTurns"`
	TodayProjects  int              `json:"todayProjects"`
	TodayTools     int              `json:"todayTools"`
	Models         []ActivityCount  `json:"models,omitempty"`
	Projects       []ActivityCount  `json:"projects,omitempty"`
	Input          int64            `json:"input"`
	Output         int64            `json:"output"`
	CacheRead      int64            `json:"cacheRead"`
	CacheWrite     int64            `json:"cacheWrite"`
	UsageRecorded  bool             `json:"usageRecorded"`
	TokenKnown     uint8            `json:"tokenKnown"`         // bits 0–3: input, output, cache read, cache write
	CacheHit       *float64         `json:"cacheHit,omitempty"` // fraction, not percent
}

type ActivityTotals struct {
	Sessions int `json:"sessions"`
	Projects int `json:"projects"`
}

type ActivityCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}
