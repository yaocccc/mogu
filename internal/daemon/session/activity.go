package session

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"
)

const ActivityWeeks = 36
const ActivityDays = 7 * ActivityWeeks

// ActivityWindow counts distinct user prompts and reported delegated turns by local calendar day,
// oldest first, ending with today.
type ActivityWindow struct {
	Start      time.Time // Monday of the oldest week
	TodayIndex int       // later cells in the current week remain blank
	Counts     [ActivityDays]int
	Stats      *DashboardStats // nil if no current statistics are available
	AsOf       time.Time       // local time used for the scan
}

// ActivityCache is an immutable, in-memory snapshot; its zero value is ready
// to use. It retains no transcript content or prompts outside the window.
type ActivityCache struct {
	ToolActivity func(kind string) ToolProjection
	revision     string // projection used to populate files
	files        map[string]ActivityFile
	shards       map[string]cachedShard // validated ledger shards keyed by absolute path
	zone         *time.Location
	start, today int
}

// ToolProjection pairs one native reader with its own receipt revision.
type ToolProjection struct {
	Read     ToolActivityReader
	Revision string
}

func (c ActivityCache) projection(source ActivitySource) ToolProjection {
	if s, ok := source.(ToolActivitySource); ok && c.ToolActivity != nil {
		if kind := s.ToolActivityKind(); kind != "" {
			return c.ToolActivity(kind)
		}
	}
	return ToolProjection{}
}

// ToolActivityReader projects final, non-overlapping work recorded by an optional tool.
type ToolActivityReader func(tool, callID string, details json.RawMessage) []ToolActivity

type ToolActivity struct {
	ID, Model string
	At        time.Time
	Turns     int
	Usage     json.RawMessage // normalized disjoint token fields
}

func NewActivityWindow(now time.Time) ActivityWindow {
	zone, today := now.Location(), ActivityDay(now)
	todayIndex := (ActivityWeeks-1)*7 + (int(now.Weekday())+6)%7
	start := today - todayIndex
	date := time.Unix(int64(start)*86400, 0).UTC()
	y, m, d := date.Date()
	window := ActivityWindow{TodayIndex: todayIndex, Start: time.Date(y, m, d, 0, 0, 0, 0, zone)}
	if ActivityDay(window.Start) < start {
		// A transition at midnight can normalize 00:00 into the previous day.
		// Use the transition instant instead (when this date first exists).
		_, window.Start = window.Start.ZoneBounds()
	}
	return window
}

// Refresh scans a single store without a ledger. An unsuccessful or
// cancelled scan returns the original cache, not partial data.
func (c ActivityCache) Refresh(ctx context.Context, source ActivitySource, now time.Time) (ActivityWindow, ActivityCache, error) {
	window := NewActivityWindow(now)
	next, err := c.scan(ctx, source, now, window, c.projection(source), nil)
	if err == nil {
		err = next.countActivity(ctx, &window, now)
	}
	if err != nil {
		return ActivityWindow{}, c, err
	}
	window.AsOf = now
	return window, next, nil
}

// Never reuse a previous snapshot's backing array during a day rollover.
func retained[T any](old []T, keep func(T) bool) (next []T) {
	for _, v := range old {
		if keep(v) {
			next = append(next, v)
		}
	}
	return
}

// The walker separately checks for path replacement, including receipt hits.
func activityVersionUnchanged(f *os.File, opened os.FileInfo) bool {
	current, err := f.Stat()
	return err == nil && SameFileVersion(opened, current)
}

func (c ActivityCache) scan(ctx context.Context, source ActivitySource, now time.Time, window ActivityWindow, projection ToolProjection, receipts *activityReceipts) (ActivityCache, error) {
	if err := ctx.Err(); err != nil {
		return c, err
	}
	zone, today, start := now.Location(), ActivityDay(now), ActivityDay(window.Start)
	next := ActivityCache{ToolActivity: c.ToolActivity, revision: projection.Revision, zone: zone, start: start, today: today, files: make(map[string]ActivityFile)}
	if source == nil {
		return c, errors.New("missing activity source")
	}
	period := ActivityRange{Zone: zone, Start: start, Today: today, ToolActivity: projection.Read}
	visit := func(path string, f *os.File, opened os.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if receipts != nil {
			key := activityFingerprint(path)
			sig, err := sourceSignature(f, opened, projection.Revision)
			if err != nil {
				return err
			}
			if prior, ok := receipts.previous[key]; ok && prior.Sig == sig && prior.Zone == zone.String() && today >= prior.Day && today < prior.Future {
				receipts.current[key] = prior
				return nil // This version's events are already durable.
			}
			defer func() {
				if data, ok := next.files[path]; ok {
					receipts.current[key] = sourceReceipt{Sig: sig, Zone: zone.String(), Day: today, Future: data.FutureDay}
				}
			}()
		}
		old := c.files[path]
		if receipts == nil && c.revision == projection.Revision && old.Info != nil && c.zone == zone && start >= c.start && today >= c.today && today < old.FutureDay &&
			SameFileVersion(old.Info, opened) && activityVersionUnchanged(f, opened) {
			if start > c.start {
				old.Prompts = retained(old.Prompts, func(p ActivitySample) bool { return p.Day >= start })
			}
			if today > c.today {
				old.Messages = retained(old.Messages, func(m ActivityMessage) bool { return m.Keep(start, today) })
			}
			next.files[path] = old
			return nil
		}
		// Read only the version opened above, even if the backend appends.
		r := io.LimitReader(f, opened.Size())
		data, err := source.Read(ctx, path, r, period)
		if err != nil {
			return err
		}
		data.Info = opened
		next.files[path] = data
		return nil
	}
	if err := source.Walk(ctx, visit); err != nil {
		return c, err
	}
	return next, nil
}

func (c ActivityCache) countActivity(ctx context.Context, window *ActivityWindow, now time.Time) error {
	// Copies can retain event IDs. For ID-less sources,
	// match a migrated fork by timestamp and content only for a locally
	// scanned parent. Never open or trust extra source-provided paths.
	type source struct {
		path string
		key  ActivityKey
	}
	legacy := map[source]bool{}
	for path, f := range c.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, p := range f.Prompts {
			if p.Key.Legacy {
				legacy[source{path, p.Key}] = true
			}
		}
	}
	aliases := make(map[ActivityKey]ActivityKey)
	for _, f := range c.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.ParentPath != "" && len(legacy) > 0 {
			for _, p := range f.Prompts {
				key := ActivityKey{Stamp: p.Key.Stamp, Digest: p.Content, Legacy: true}
				if !p.Key.Legacy && legacy[source{f.ParentPath, key}] {
					aliases[p.Key] = key
				}
			}
		}
	}
	prompts, messages := map[ActivityKey]bool{}, map[ActivityKey]bool{}
	stats := newDashboardCounts(now, c.start, window)
	for _, path := range dashboardFileOrder(c.files) {
		f := c.files[path]
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, p := range f.Prompts {
			key := cmp.Or(aliases[p.Key], p.Key)
			if !prompts[key] {
				prompts[key] = true
				stats.turns(f, path, p.Day, 1)
			}
		}
		for _, msg := range f.Messages {
			if !messages[msg.Key] {
				messages[msg.Key] = true
				stats.addMessage(f, path, msg)
			}
		}
	}
	window.Stats = stats.finish()
	return ctx.Err()
}
