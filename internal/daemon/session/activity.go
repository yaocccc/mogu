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

// ActivityCache configures a dashboard activity scan; its zero value is ready
// to use. Reuse across scans is governed by on-disk ledger receipts, not
// retained file payloads in memory.
type ActivityCache struct {
	ToolActivity func(kind string) ToolProjection
	scanned      int // files parsed during the last scan (for tests)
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

// Refresh scans a single store without a ledger.
func (c ActivityCache) Refresh(ctx context.Context, source ActivitySource, now time.Time) (ActivityWindow, ActivityCache, error) {
	window := NewActivityWindow(now)
	files, err := c.scan(ctx, source, now, window, c.projection(source), nil)
	if err == nil {
		err = countActivity(ctx, files, ActivityDay(window.Start), &window, now)
	}
	if err != nil {
		return ActivityWindow{}, c, err
	}
	window.AsOf = now
	return window, ActivityCache{ToolActivity: c.ToolActivity, scanned: len(files)}, nil
}

func (c ActivityCache) scan(ctx context.Context, source ActivitySource, now time.Time, window ActivityWindow, projection ToolProjection, receipts *activityReceipts) (map[string]ActivityFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source == nil {
		return nil, errors.New("missing activity source")
	}
	zone, today, start := now.Location(), ActivityDay(now), ActivityDay(window.Start)
	files := make(map[string]ActivityFile)
	period := ActivityRange{Zone: zone, Start: start, Today: today, ToolActivity: projection.Read}
	visit := func(path string, f *os.File, opened os.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var receiptKey string
		var receiptSig sourceVersion
		if receipts != nil {
			receiptKey = activityFingerprint(path)
			var err error
			receiptSig, err = sourceSignature(f, opened, projection.Revision)
			if err != nil {
				return err
			}
			if prior, ok := receipts.previous[receiptKey]; ok && prior.Sig == receiptSig && prior.Zone == zone.String() && today >= prior.Day && today < prior.Future {
				receipts.current[receiptKey] = prior
				return nil // This version's events are already durable.
			}
		}
		// Read only the version opened above, even if the backend appends.
		r := io.LimitReader(f, opened.Size())
		data, err := source.Read(ctx, path, r, period)
		if err != nil {
			return err
		}
		files[path] = data
		if receipts != nil {
			receipts.current[receiptKey] = sourceReceipt{Sig: receiptSig, Zone: zone.String(), Day: today, Future: data.FutureDay}
		}
		return nil
	}
	if err := source.Walk(ctx, visit); err != nil {
		return nil, err
	}
	return files, nil
}

func countActivity(ctx context.Context, files map[string]ActivityFile, start int, window *ActivityWindow, now time.Time) error {
	// Copies can retain event IDs. For ID-less sources,
	// match a migrated fork by timestamp and content only for a locally
	// scanned parent. Never open or trust extra source-provided paths.
	type source struct {
		path string
		key  ActivityKey
	}
	legacy := map[source]bool{}
	for path, f := range files {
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
	for _, f := range files {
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
	stats := newDashboardCounts(now, start, window)
	for _, path := range dashboardFileOrder(files) {
		f := files[path]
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
