package session

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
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
	AsOf       time.Time       // local time used for the scan; zero for legacy snapshots
}

// ActivityCache is an immutable, in-memory snapshot; its zero value is ready
// to use. It retains no transcript content or prompts outside the window.
type ActivityCache struct {
	ToolActivity         ToolActivityReader
	ToolActivityRevision string // scopes Pi source receipts to a particular projection
	files                map[string]activityFile
	zone                 *time.Location
	start, today         int
}

// ToolActivityReader projects final, non-overlapping work recorded by an optional tool.
type ToolActivityReader func(tool, callID string, details json.RawMessage) []ToolActivity

type ToolActivity struct {
	ID, Model string
	At        time.Time
	Turns     int
	Usage     json.RawMessage // same normalized token fields as a Pi assistant message
}

type activityKey struct {
	stamp  time.Time // normalized to UTC for comparisons across timestamp formats
	digest [sha256.Size]byte
	legacy bool
}

type activitySample struct {
	key     activityKey
	content [sha256.Size]byte // fallback fingerprint for copies migrated from v1
	day     int
}

type activityFile struct {
	info            os.FileInfo
	parent, id, cwd string
	messages        []dashboardMessage // assistant metadata and today's other message activity
	prompts         []activitySample
	futureDay       int // earliest omitted future day, or math.MaxInt
}

func activityDay(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func NewActivityWindow(now time.Time) ActivityWindow {
	zone, today := now.Location(), activityDay(now)
	todayIndex := (ActivityWeeks-1)*7 + (int(now.Weekday())+6)%7
	start := today - todayIndex
	date := time.Unix(int64(start)*86400, 0).UTC()
	y, m, d := date.Date()
	window := ActivityWindow{TodayIndex: todayIndex, Start: time.Date(y, m, d, 0, 0, 0, 0, zone)}
	if activityDay(window.Start) < start {
		// A transition at midnight can normalize 00:00 into the previous day.
		// Use the transition instant instead (when this date first exists).
		_, window.Start = window.Start.ZoneBounds()
	}
	return window
}

// Refresh scans the agent's normal sessions tree without a CWD filter. An
// unsuccessful or cancelled scan returns the original cache, not partial data.
func (c ActivityCache) Refresh(ctx context.Context, root string, now time.Time) (ActivityWindow, ActivityCache, error) {
	window := NewActivityWindow(now)
	next, err := c.scan(ctx, DashboardSource{AgentDir: root}, now, window, nil)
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

func (c ActivityCache) scan(ctx context.Context, source DashboardSource, now time.Time, window ActivityWindow, receipts *activityReceipts) (ActivityCache, error) {
	if err := ctx.Err(); err != nil {
		return c, err
	}
	zone, today, start := now.Location(), activityDay(now), activityDay(window.Start)
	next := ActivityCache{ToolActivity: c.ToolActivity, ToolActivityRevision: c.ToolActivityRevision, zone: zone, start: start, today: today, files: make(map[string]activityFile)}
	revision := c.ToolActivityRevision
	if source.CodexHome != nil {
		revision = ""
	}
	visit := func(path string, f *os.File, opened os.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if receipts != nil {
			key := activityFingerprint(path)
			sig, err := sourceSignature(f, opened, revision)
			if err != nil {
				return err
			}
			if prior, ok := receipts.previous[key]; ok && prior.Sig == sig && prior.Zone == zone.String() && today >= prior.Day && today < prior.Future {
				receipts.current[key] = prior
				return nil // This version's events are already durable.
			}
			defer func() {
				if data, ok := next.files[path]; ok {
					receipts.current[key] = sourceReceipt{Sig: sig, Zone: zone.String(), Day: today, Future: data.futureDay}
				}
			}()
		}
		old := c.files[path]
		if receipts == nil && old.info != nil && c.zone == zone && start >= c.start && today >= c.today && today < old.futureDay &&
			SameFileVersion(old.info, opened) && checkSessionFileVersion(path, opened) == nil {
			if start > c.start {
				old.prompts = retained(old.prompts, func(p activitySample) bool { return p.day >= start })
			}
			if today > c.today {
				old.messages = retained(old.messages, func(m dashboardMessage) bool { return m.keep(start, today) })
			}
			next.files[path] = old
			return nil
		}
		// Read only the version opened above, even if the backend appends.
		r := io.LimitReader(f, opened.Size())
		if source.CodexHome != nil {
			data, err := readRollout(ctx, path, r, zone, start, today)
			if err != nil {
				return err
			}
			next.files[path] = data
			return nil
		}
		data, err := readActivityFile(ctx, r, zone, start, today, c.ToolActivity)
		if err != nil {
			return err
		}
		if err := checkSessionFileIdentity(path, opened); err != nil {
			return err
		}
		data.info = opened
		if data.parent != "" {
			if !filepath.IsAbs(data.parent) {
				data.parent = filepath.Join(filepath.Dir(path), data.parent)
			}
			data.parent = filepath.Clean(data.parent)
		}
		next.files[path] = data
		return nil
	}
	if source.CodexHome != nil {
		if err := walkRollouts(ctx, source.CodexHome, visit); err != nil {
			return c, err
		}
	} else {
		dir, err := filepath.Abs(filepath.Join(source.AgentDir, "sessions"))
		if err != nil {
			return c, err
		}
		if err := walkSessionFiles(dir, visit); err != nil {
			return c, err
		}
	}
	return next, nil
}

func (c ActivityCache) countActivity(ctx context.Context, window *ActivityWindow, now time.Time) error {
	// Native v2+ forks/copies retain entry IDs. A v1 source has no IDs;
	// match its migrated fork by timestamp and content only for a locally
	// scanned parent. Never open or trust extra paths from session headers.
	type source struct {
		path string
		key  activityKey
	}
	legacy := map[source]bool{}
	for path, f := range c.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, p := range f.prompts {
			if p.key.legacy {
				legacy[source{path, p.key}] = true
			}
		}
	}
	aliases := make(map[activityKey]activityKey)
	for _, f := range c.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.parent != "" && len(legacy) > 0 {
			for _, p := range f.prompts {
				key := activityKey{stamp: p.key.stamp, digest: p.content, legacy: true}
				if !p.key.legacy && legacy[source{f.parent, key}] {
					aliases[p.key] = key
				}
			}
		}
	}
	prompts, messages := map[activityKey]bool{}, map[activityKey]bool{}
	stats := newDashboardCounts(now, c.start, window)
	for _, path := range dashboardFileOrder(c.files) {
		f := c.files[path]
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, p := range f.prompts {
			key := cmp.Or(aliases[p.key], p.key)
			if !prompts[key] {
				prompts[key] = true
				stats.turns(f, path, p.day, 1)
			}
		}
		for _, msg := range f.messages {
			if !messages[msg.key] {
				messages[msg.key] = true
				stats.addMessage(f, path, msg)
			}
		}
	}
	window.Stats = stats.finish()
	return ctx.Err()
}

type activityRecord struct {
	Type, ID  string
	Timestamp activityJSON
	Message   struct {
		Role, Model, ToolName, ToolCallID string
		Details                           activityJSON
		Timestamp                         activityJSON
		Content, Usage                    activityJSON
	}
}

func activityTimestamp(raw []byte) time.Time {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return time.Time{}
	}
	if raw[0] == '"' {
		var stamp time.Time
		if json.Unmarshal(raw, &stamp) == nil {
			return stamp
		}
	} else {
		var millis int64
		if json.Unmarshal(raw, &millis) == nil {
			return time.UnixMilli(millis)
		}
	}
	return time.Time{}
}

// Check cancellation between chunks of a record as well as between records.
type activityReader struct {
	ctx context.Context
	r   io.Reader
}

func (r activityReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func readActivityFile(ctx context.Context, r io.Reader, zone *time.Location, start, today int, toolActivity ToolActivityReader) (activityFile, error) {
	data := activityFile{futureDay: math.MaxInt}
	reader := bufio.NewReaderSize(activityReader{ctx: ctx, r: r}, 32*1024)
	raw, err := readScanRecord(reader, nil)
	if err != nil && !errors.Is(err, io.EOF) {
		return data, err
	}
	var header struct{ Type, ParentSession, ID, CWD string }
	if json.Unmarshal(raw, &header) != nil || header.Type != "session" {
		return data, nil
	}
	data.parent, data.id, data.cwd = header.ParentSession, header.ID, header.CWD
	var compact bytes.Buffer
	for !errors.Is(err, io.EOF) {
		if err := ctx.Err(); err != nil {
			return data, err
		}
		raw, err = readScanRecord(reader, raw[:0])
		if err != nil && !errors.Is(err, io.EOF) {
			return data, err
		}
		var e activityRecord
		parseErr := json.Unmarshal(raw, &e)
		// As in readSessionSummary, a second header ends this owner's history.
		if e.Type == "session" {
			break
		}
		if parseErr != nil || e.Type != "message" {
			continue
		}
		stamp := activityTimestamp(e.Timestamp)
		if stamp.IsZero() {
			// Older/native records can carry time only inside the message.
			stamp = activityTimestamp(e.Message.Timestamp)
		}
		if stamp.IsZero() {
			continue
		}
		day := activityDay(stamp.In(zone))
		if !data.inWindow(day, start, today) {
			continue
		}
		if e.Message.Role == "toolResult" && toolActivity != nil && len(e.Message.Details) > 0 {
			for _, task := range toolActivity(e.Message.ToolName, e.Message.ToolCallID, json.RawMessage(e.Message.Details)) {
				at := task.At
				if at.IsZero() {
					at = stamp
				}
				taskDay := activityDay(at.In(zone))
				if !data.inWindow(taskDay, start, today) || task.ID == "" || task.Turns < 0 {
					continue
				}
				key := activityKey{stamp: at.UTC(), digest: sha256.Sum256([]byte("tool-activity\x00" + e.Message.ToolName + "\x00" + task.ID))}
				m := dashboardMessage{activitySample: activitySample{day: taskDay, key: key}, assistant: true, model: task.Model, delegatedTurns: new(task.Turns)}
				if taskDay > today-TokenUsageDays {
					m.usage = parseDashboardUsage(task.Usage)
				}
				data.messages = append(data.messages, m)
			}
		}
		data.addDashboardMessage(e, stamp, day, start, today, &compact)
	}
	return data, nil
}

func (f *activityFile) inWindow(day, start, today int) bool {
	if day > today {
		f.futureDay = min(f.futureDay, day)
	}
	return day >= start && day <= today
}
