package activity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math"
	"path/filepath"
	"strconv"
	"time"

	scan "github.com/yaocccc/mogu/internal/daemon/backend/activity"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Borrow fields only for the lifetime of the current record. Tool results,
// text, image data and arguments are never unmarshaled into the scan cache.
type activityJSON []byte

func (v *activityJSON) UnmarshalJSON(b []byte) error { *v = b; return nil }

// Pi normalizes assistant.message.usage into disjoint input, cache read
// and cache write categories. Parse independently: null, absent, negative
// or malformed fields do not invalidate the other measurements.
func parseDashboardUsage(raw []byte) *session.ActivityUsage {
	var fields struct{ Input, Output, CacheRead, CacheWrite activityJSON }
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	var u session.ActivityUsage
	for i, f := range [...]activityJSON{fields.Input, fields.Output, fields.CacheRead, fields.CacheWrite} {
		if n, err := strconv.ParseInt(string(f), 10, 64); err == nil && n >= 0 {
			u.Values[i] = n
			u.Known |= 1 << i
		}
	}
	if u.Known == 0 {
		return nil
	}
	return &u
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

func (Source) Read(ctx context.Context, path string, r io.Reader, period session.ActivityRange) (session.ActivityFile, error) {
	zone, start, today, toolActivity := period.Zone, period.Start, period.Today, period.ToolActivity
	data := session.ActivityFile{FutureDay: math.MaxInt}
	reader := scan.NewReader(ctx, r)
	raw, err := scan.ReadRecord(reader, nil)
	if err != nil && !errors.Is(err, io.EOF) {
		return data, err
	}
	var header struct{ Type, ParentSession, ID, CWD string }
	if json.Unmarshal(raw, &header) != nil || header.Type != "session" {
		return data, nil
	}
	data.ParentPath, data.ID, data.CWD = header.ParentSession, header.ID, header.CWD
	if data.ParentPath != "" {
		if !filepath.IsAbs(data.ParentPath) {
			data.ParentPath = filepath.Join(filepath.Dir(path), data.ParentPath)
		}
		data.ParentPath = filepath.Clean(data.ParentPath)
	}
	var compact bytes.Buffer
	for !errors.Is(err, io.EOF) {
		if err := ctx.Err(); err != nil {
			return data, err
		}
		raw, err = scan.ReadRecord(reader, raw[:0])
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
		day := session.ActivityDay(stamp.In(zone))
		if !data.InWindow(day, start, today) {
			continue
		}
		if e.Message.Role == "toolResult" && toolActivity != nil && len(e.Message.Details) > 0 {
			for _, task := range toolActivity(e.Message.ToolName, e.Message.ToolCallID, json.RawMessage(e.Message.Details)) {
				at := task.At
				if at.IsZero() {
					at = stamp
				}
				taskDay := session.ActivityDay(at.In(zone))
				if !data.InWindow(taskDay, start, today) || task.ID == "" || task.Turns < 0 {
					continue
				}
				key := session.ActivityKey{Stamp: at.UTC(), Digest: sha256.Sum256([]byte("tool-activity\x00" + e.Message.ToolName + "\x00" + task.ID))}
				m := session.ActivityMessage{ActivitySample: session.ActivitySample{Day: taskDay, Key: key}, Assistant: true, Model: task.Model, DelegatedTurns: new(task.Turns)}
				if taskDay > today-session.TokenUsageDays {
					m.Usage = parseDashboardUsage(task.Usage)
				}
				data.Messages = append(data.Messages, m)
			}
		}
		addDashboardMessage(&data, e, stamp, day, start, today, &compact)
	}
	return data, nil
}

func addDashboardMessage(f *session.ActivityFile, e activityRecord, stamp time.Time, day, start, today int, buf *bytes.Buffer) {
	role := e.Message.Role
	m := session.ActivityMessage{Assistant: role == "assistant", Model: e.Message.Model}
	m.Day = day
	if role == "" || role != "user" && !m.Keep(start, today) {
		return
	}
	m.Key = session.ActivityKey{Stamp: stamp.UTC(), Legacy: e.ID == ""}
	if !m.Key.Legacy {
		m.Key.Digest = sha256.Sum256([]byte(e.ID))
	}
	// Only ID-less records and potential forks need a second fingerprint.
	// Preserve the v1 prompt digest and the role/model/usage message digest.
	if m.Key.Legacy || f.ParentPath != "" {
		buf.Reset()
		if role != "user" {
			buf.WriteString(role)
			buf.WriteByte(0)
			buf.WriteString(m.Model)
			buf.WriteByte(0)
		}
		if len(e.Message.Content) > 0 {
			_ = json.Compact(buf, e.Message.Content)
		}
		if role != "user" {
			buf.WriteByte(0)
			_ = json.Compact(buf, e.Message.Usage)
		}
		m.Content = sha256.Sum256(buf.Bytes())
		if m.Key.Legacy {
			m.Key.Digest = m.Content
		}
		if buf.Cap() > 1<<20 {
			*buf = bytes.Buffer{}
		}
	}
	if role == "user" {
		f.Prompts = append(f.Prompts, m.ActivitySample)
		return
	}
	if m.Assistant {
		if day > today-session.TokenUsageDays {
			m.Usage = parseDashboardUsage(e.Message.Usage)
		}
		// Count yesterday too: after a timezone change its responses can fall
		// on the new local today, and a ledger event is not counted again.
		// Summaries still add calls only for the current local day.
		if day >= today-1 {
			var parts []struct{ Type string }
			if json.Unmarshal(e.Message.Content, &parts) == nil {
				for _, part := range parts {
					if part.Type == "toolCall" {
						m.Calls++
					}
				}
			}
		}
	}
	f.Messages = append(f.Messages, m)
}
