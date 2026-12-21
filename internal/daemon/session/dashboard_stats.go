package session

import (
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"
	"time"
)

// DashboardStats summarizes recorded history across projects. Models count
// assistant responses; model usage, project turns and token usage cover
// the last seven local calendar days, including today.
type DashboardStats struct {
	// nil on older cached snapshots. Counts distinct contributors to the heatmap.
	ActivityTotals *ActivityTotals  // original 16-week cache; exact only for that width
	ByWeeks        []ActivityTotals `json:"byWeeks,omitempty"` // index 0 = newest week; cumulative, never sums weekly uniques

	TodaySessions, TodayTurns, TodayProjects, TodayTools int
	Models, Projects                                     []ActivityCount
	Input, Output, CacheRead, CacheWrite                 int64
	UsageRecorded                                        bool        // at least one valid token measurement in the window
	TokenKnown                                           TokenFields // fields with at least one valid, non-overflowing measurement
	CacheHit                                             *float64    `json:"cacheHit,omitempty"` // fraction from responses reporting all three input categories
}

type ActivityTotals struct{ Sessions, Projects int }

func (s *DashboardStats) TotalsForWeeks(weeks int) *ActivityTotals {
	if weeks > 0 && weeks <= len(s.ByWeeks) {
		return &s.ByWeeks[weeks-1]
	}
	if weeks == DashboardWeeks {
		return s.ActivityTotals
	}
	return nil
}

type ActivityCount struct {
	Name  string
	Count int
}

const DashboardWeeks = 16
const TokenUsageDays = 7

type TokenFields uint8

const (
	TokenInput TokenFields = 1 << iota
	TokenOutput
	TokenCacheRead
	TokenCacheWrite
	AllTokenFields = TokenInput | TokenOutput | TokenCacheRead | TokenCacheWrite
)

// ActivityUsage records disjoint input, output, cache read and cache write
// token counts, in TokenFields bit order. Unknown values are not zeroes.
type ActivityUsage struct {
	Values [4]int64
	Known  TokenFields
}

// Early shards stored named totals but not field presence. A positive
// measured value is recoverable; a zero needs confirmation from its source.
func (u *ActivityUsage) UnmarshalJSON(raw []byte) error {
	type stored ActivityUsage
	if err := json.Unmarshal(raw, (*stored)(u)); err != nil {
		return err
	}
	if u.Known == 0 {
		var old struct{ Input, Output, CacheRead, CacheWrite json.RawMessage }
		if err := json.Unmarshal(raw, &old); err != nil {
			return err
		}
		for i, field := range [...]json.RawMessage{old.Input, old.Output, old.CacheRead, old.CacheWrite} {
			if n, err := strconv.ParseInt(string(field), 10, 64); err == nil && n > 0 {
				u.Values[i] = n
				u.Known |= 1 << i
			}
		}
	}
	return nil
}

// Give locally present parents priority over inherited fork records. Copies
// without lineage are attributed to the first path in deterministic order.
func dashboardFileOrder(files map[string]ActivityFile) []string {
	paths := slices.Sorted(maps.Keys(files))
	seen := make(map[string]bool, len(files))
	order := make([]string, 0, len(files))
	for _, path := range paths {
		start := len(order)
		for !seen[path] {
			f, ok := files[path]
			if !ok {
				break
			}
			seen[path] = true
			order = append(order, path)
			path = f.ParentPath
		}
		slices.Reverse(order[start:])
	}
	return order
}

type dashboardCounts struct {
	window                         *ActivityWindow
	stats                          DashboardStats
	today, firstDay                int
	overflow                       TokenFields
	eligibleInput, eligibleReads   float64
	sessions, activeProjects       map[string]bool
	windowSessions, windowProjects map[string]int // newest active week of each distinct contributor
	models, projects               map[string]int
}

func newDashboardCounts(now time.Time, firstDay int, window *ActivityWindow) dashboardCounts {
	return dashboardCounts{window: window,
		today: ActivityDay(now), firstDay: firstDay,
		windowSessions: map[string]int{}, windowProjects: map[string]int{},
		sessions: map[string]bool{}, activeProjects: map[string]bool{},
		projects: map[string]int{}, models: map[string]int{},
	}
}

func markActive(f ActivityFile, path string, sessions, projects map[string]bool) {
	id := cmp.Or(f.ID, path)
	sessions[id] = true
	if f.CWD != "" {
		projects[f.CWD] = true
	}
}

func (d *dashboardCounts) turns(f ActivityFile, path string, day, n int) {
	if n <= 0 || day < d.firstDay || day > d.today {
		return
	}
	d.window.Counts[day-d.firstDay] += n
	week := (day - d.firstDay) / 7
	id := cmp.Or(f.ID, path)
	d.windowSessions[id] = max(d.windowSessions[id], week)
	if f.CWD != "" {
		d.windowProjects[f.CWD] = max(d.windowProjects[f.CWD], week)
	}
	if day == d.today {
		d.stats.TodayTurns += n
		markActive(f, path, d.sessions, d.activeProjects)
	}
	if day >= d.today-6 && f.CWD != "" {
		d.projects[f.CWD] += n
	}
}

func (d *dashboardCounts) addMessage(f ActivityFile, path string, m ActivityMessage) {
	responses := 1
	if m.DelegatedTurns != nil {
		responses = *m.DelegatedTurns
		d.turns(f, path, m.Day, responses)
	}
	if m.Day == d.today {
		markActive(f, path, d.sessions, d.activeProjects)
		d.stats.TodayTools += m.Calls
	}
	// Recheck the shared seven-day window on replay and across local midnight.
	if !m.Assistant || m.Day <= d.today-TokenUsageDays {
		return
	}
	if m.Model != "" && responses > 0 {
		d.models[m.Model] += responses
	}
	u := m.Usage
	if u == nil || u.Known == 0 {
		return
	} // An unmetered response is not a zero measurement.
	d.stats.UsageRecorded = true
	for i, total := range [...]*int64{&d.stats.Input, &d.stats.Output, &d.stats.CacheRead, &d.stats.CacheWrite} {
		bit := TokenFields(1 << i)
		if u.Known&bit == 0 || d.overflow&bit != 0 {
			continue
		}
		if u.Values[i] > math.MaxInt64-*total {
			d.overflow |= bit
			d.stats.TokenKnown &^= bit
			*total = 0
			continue
		}
		d.stats.TokenKnown |= bit
		*total += u.Values[i]
	}
	// Do not combine a cache-read numerator from one sample with a
	// differently-covered input denominator from other samples.
	const inputs = TokenInput | TokenCacheRead | TokenCacheWrite
	if u.Known&inputs == inputs {
		d.eligibleReads += float64(u.Values[2])
		d.eligibleInput += float64(u.Values[0]) + float64(u.Values[2]) + float64(u.Values[3])
	}
}

func sortedActivityCounts(values map[string]int) []ActivityCount {
	out := make([]ActivityCount, 0, len(values))
	for name, count := range values {
		out = append(out, ActivityCount{name, count})
	}
	slices.SortFunc(out, func(a, b ActivityCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name))
	})
	return out
}

func (d *dashboardCounts) finish() *DashboardStats {
	if d.eligibleInput > 0 {
		rate := d.eligibleReads / d.eligibleInput
		d.stats.CacheHit = &rate
	}
	d.stats.ByWeeks = make([]ActivityTotals, ActivityWeeks)
	for _, week := range d.windowSessions {
		d.stats.ByWeeks[ActivityWeeks-1-week].Sessions++
	}
	for _, week := range d.windowProjects {
		d.stats.ByWeeks[ActivityWeeks-1-week].Projects++
	}
	for i := 1; i < ActivityWeeks; i++ {
		d.stats.ByWeeks[i].Sessions += d.stats.ByWeeks[i-1].Sessions
		d.stats.ByWeeks[i].Projects += d.stats.ByWeeks[i-1].Projects
	}
	d.stats.ActivityTotals = &d.stats.ByWeeks[DashboardWeeks-1]
	d.stats.TodaySessions = len(d.sessions)
	d.stats.TodayProjects = len(d.activeProjects)
	d.stats.Models = sortedActivityCounts(d.models)
	d.stats.Projects = sortedActivityCounts(d.projects)
	return &d.stats
}
