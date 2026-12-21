package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/statefile"
)

// The Dashboard's private cache, ported from pi-goui ui/activity_disk.go. It
// stores only aggregates: no session file list, message IDs, prompts or
// credentials. Unlike pi-goui (~/.pi/cache/pi-goui/dashboard-v1) it lives in
// Mogu's own state directory:
//
//	<state>/dashboard/<hash of store set>.json     first-paint snapshot
//	<state>/dashboard/<hash of store>.json.ledger/ per-day event shards
//
// Store ledgers survive reordering, renaming, adding or disabling instances.
// A snapshot, unlike its component ledgers, belongs to the exact source set.
const (
	dashboardCacheDir   = "dashboard"
	dashboardCacheLimit = 256 << 10
)

// A read-only activity source is an optional driver capability. Pass the
// registered owner so promoted methods cannot grant a wrapper store access.
type dashboardProvider interface {
	DashboardSource(driver.Driver) (string, session.ActivitySource)
}

func dashboardSource(d driver.Driver) (string, session.DashboardSource) {
	if p, ok := d.(dashboardProvider); ok {
		if key, reader := p.DashboardSource(d); key != "" && reader != nil {
			return key, session.DashboardSource{Reader: reader}
		}
	}
	return "", session.DashboardSource{}
}

func dashboardSources(s *Server) (string, []session.DashboardSource) {
	// Only actual adapters can supply a validated store. A configuration
	// string or a default in the environment isn't authority to scan it.
	stores := map[string]session.DashboardSource{}
	for _, instance := range s.backends.Instances() {
		if key, source := dashboardSource(instance.Driver); key != "" {
			stores[key] = source
		}
	}
	keys := slices.Sorted(maps.Keys(stores))
	var sources []session.DashboardSource
	for _, key := range keys {
		source := stores[key]
		source.Ledger = fmt.Sprintf("%x.json.ledger", sha256.Sum256([]byte(key)))
		sources = append(sources, source)
	}
	state, err := filepath.Abs(s.cfg.StateDir)
	if s.cfg.StateDir == "" || err != nil || len(sources) == 0 {
		return "", sources
	}
	set := sha256.Sum256([]byte(strings.Join(keys, "\x00")))
	return filepath.Join(state, dashboardCacheDir, fmt.Sprintf("%x.json", set)), sources
}

type storedActivity struct {
	Day           string                  `json:"day"`
	Counts        []int                   `json:"counts"`
	AsOf          time.Time               `json:"asOf"`
	Zone          string                  `json:"zone,omitempty"`
	Stats         *session.DashboardStats `json:"stats,omitempty"`
	TokenCoverage bool                    `json:"tokenCoverage,omitempty"`
	ModelDays     int                     `json:"modelDays,omitempty"`
	TokenDays     int                     `json:"tokenDays,omitempty"`
}

// loadActivityWindow reads a snapshot; nil when absent, invalid or from the
// future. Statistics are kept only for the same local day and zone.
func loadActivityWindow(path string, now time.Time) *session.ActivityWindow {
	var s storedActivity
	if statefile.ReadJSON(path, dashboardCacheLimit, nil, &s) != nil || len(s.Counts) != session.ActivityDays {
		return nil
	}
	if s.AsOf.IsZero() || s.AsOf.After(now) || s.Day != s.AsOf.Format(time.DateOnly) {
		return nil
	}
	date, err := time.ParseInLocation(time.DateOnly, s.Day, now.Location())
	if err != nil || s.Day > now.Format(time.DateOnly) {
		return nil
	}
	window := session.NewActivityWindow(date)
	total := 0
	for i, n := range s.Counts {
		if n < 0 || n > math.MaxInt-total || (i > window.TodayIndex && n != 0) {
			return nil
		}
		total += n
		window.Counts[i] = n
	}
	window.AsOf = s.AsOf.In(now.Location())
	_, offset := s.AsOf.Zone()
	_, localOffset := window.AsOf.Zone()
	if s.Zone == now.Location().String() && offset == localOffset && sameActivityDate(window.AsOf, now) && s.TokenDays == session.TokenUsageDays && s.Stats != nil && validActivityStats(s.Stats) {
		if s.ModelDays != session.TokenUsageDays {
			s.Stats.Models = nil
		}
		if !s.TokenCoverage {
			s.Stats.Input, s.Stats.Output, s.Stats.CacheRead, s.Stats.CacheWrite = 0, 0, 0, 0
			s.Stats.TokenKnown, s.Stats.UsageRecorded, s.Stats.CacheHit = 0, false, nil
		}
		window.Stats = s.Stats
	}
	return &window
}

func validActivityStats(s *session.DashboardStats) bool {
	if len(s.ByWeeks) != 0 && len(s.ByWeeks) != session.ActivityWeeks {
		return false
	}
	for _, totals := range s.ByWeeks {
		if totals.Sessions < 0 || totals.Projects < 0 {
			return false
		}
	}
	if totals := s.ActivityTotals; totals != nil && (totals.Sessions < 0 || totals.Projects < 0) {
		return false
	}
	if r := s.CacheHit; r != nil && (math.IsNaN(*r) || *r < 0 || *r > 1) {
		return false
	}
	if s.TokenKnown&^session.AllTokenFields != 0 || (s.TokenKnown != 0 && !s.UsageRecorded) {
		return false
	}
	if s.TodaySessions < 0 || s.TodayTurns < 0 || s.TodayProjects < 0 || s.TodayTools < 0 ||
		s.Input < 0 || s.Output < 0 || s.CacheRead < 0 || s.CacheWrite < 0 {
		return false
	}
	nameBudget := dashboardCacheLimit
	for _, list := range [][]session.ActivityCount{s.Models, s.Projects} {
		total := 0
		for _, entry := range list {
			nameBudget -= len(entry.Name) + 1
			if nameBudget < 0 || entry.Name == "" || entry.Count <= 0 || entry.Count > math.MaxInt-total {
				return false
			}
			total += entry.Count
		}
	}
	return true
}

// saveActivityWindow atomically replaces the snapshot (0600 in a 0700 dir).
func saveActivityWindow(path string, w session.ActivityWindow) error {
	data := storedActivity{
		Day: w.Start.AddDate(0, 0, w.TodayIndex).Format(time.DateOnly), Counts: w.Counts[:], AsOf: w.AsOf,
	}
	if w.Stats != nil && !w.AsOf.IsZero() && validActivityStats(w.Stats) {
		data.Zone = w.AsOf.Location().String()
		data.Stats = w.Stats
		data.TokenDays = session.TokenUsageDays
		data.ModelDays = session.TokenUsageDays
		data.TokenCoverage = true
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if len(raw) > dashboardCacheLimit {
		// Keep the heatmap useful even if the project/model list is too large.
		data.Stats = nil
		if raw, err = json.Marshal(data); err != nil {
			return err
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return statefile.WriteOptions{Pattern: ".activity-*.tmp"}.Write(path, raw)
}

func sameActivityDate(a, b time.Time) bool {
	return !a.IsZero() && !b.IsZero() && a.Location().String() == b.Location().String() &&
		a.Year() == b.Year() && a.YearDay() == b.YearDay()
}
