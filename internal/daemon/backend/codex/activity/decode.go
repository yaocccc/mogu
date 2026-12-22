package activity

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	scan "github.com/yaocccc/mogu/internal/daemon/backend/activity"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Only decode metadata. In particular, never keep user text, response content,
// tool arguments or the instructions embedded in session_meta.
type codexActivityRecord struct {
	Type      string
	Timestamp time.Time
	Ordinal   *uint64
	Payload   struct {
		Type, ID, Cwd, Model string
		ThreadID             string `json:"thread_id"`
		TurnID               string `json:"turn_id"`
		ForkedFrom           string `json:"forked_from_id"`
		Version              string `json:"cli_version"`
		ForkStart            uint64 `json:"forked_from_ordinal_exclusive"`
		AgentStart           uint64 `json:"subagent_history_start_ordinal"`
		Item                 struct{ Type string }
		Info                 struct {
			Last  *codexActivityTokens `json:"last_token_usage"`
			Total *codexActivityTokens `json:"total_token_usage"`
		}
		Usage       *codexActivityTokens
		ThreadUsage *codexActivityTokens `json:"thread_token_usage"`
	}
}

type codexActivityTokens struct {
	Input  *int64 `json:"input_tokens"`
	Output *int64 `json:"output_tokens"`
	Read   *int64 `json:"cached_input_tokens"`
	Write  *int64 `json:"cache_write_input_tokens"`
	Total  *int64 `json:"total_tokens"`
}

// Native input includes cached tokens. The dashboard categories are disjoint;
// reasoning is already part of output. Codex defaults absent cache writes to 0.
func (t codexActivityTokens) usage() *session.ActivityUsage {
	var u session.ActivityUsage
	for i, n := range []*int64{t.Input, t.Output, t.Read, t.Write} {
		if n != nil && *n >= 0 {
			u.Values[i], u.Known = *n, u.Known|1<<i
		}
	}
	if t.Write == nil && u.Known&session.TokenCacheRead != 0 {
		u.Known |= session.TokenCacheWrite
	}
	if u.Known&session.TokenInput != 0 {
		if u.Values[2] > u.Values[0] || u.Values[3] > u.Values[0]-u.Values[2] {
			return nil
		}
		u.Values[0] -= u.Values[2] + u.Values[3]
	}
	if u.Known == 0 || u.Values == [4]int64{} {
		return nil
	}
	return &u
}

// A token_count may repeat on a rate-limit refresh, and modern rollouts
// can also record the same call as token_usage_record. Compare thread-wide
// counters, not last-call sizes: consecutive calls can cost the same.
type codexActivityMeter struct {
	total *codexActivityTokens
	last  *session.ActivityUsage
}

func (m *codexActivityMeter) observe(last, total *codexActivityTokens) *session.ActivityUsage {
	if total != nil && total.Total == nil && total.Input == nil && total.Output == nil {
		total = nil
	}
	if prev := m.total; total != nil && prev != nil {
		increased := func(n, old *int64) bool { return n != nil && old != nil && *n > *old }
		if total.Total != nil && prev.Total != nil {
			if *total.Total <= *prev.Total {
				return nil
			}
		} else if !increased(total.Input, prev.Input) && !increased(total.Output, prev.Output) {
			return nil
		}
		if last == nil {
			// Only take a delta between two observations. Never charge an
			// inherited or resumed thread's lifetime usage to its first turn.
			delta := func(n, old *int64) *int64 {
				if n != nil && old != nil && *old >= 0 && *n >= *old {
					return new(*n - *old)
				}
				return nil
			}
			last = &codexActivityTokens{
				Input: delta(total.Input, prev.Input), Output: delta(total.Output, prev.Output),
				Read: delta(total.Read, prev.Read), Write: delta(total.Write, prev.Write),
			}
		}
	}
	if total != nil {
		m.total = total
	}
	if last == nil {
		return nil
	}
	u := last.usage()
	if u == nil || total == nil && m.last != nil && *u == *m.last {
		return nil
	}
	m.last = u
	return u
}

func readCodexActivityFile(ctx context.Context, r io.Reader, zone *time.Location, start, today int) (session.ActivityFile, error) {
	f := session.ActivityFile{FutureDay: math.MaxInt}
	reader := scan.NewReader(ctx, r)
	line, err := scan.ReadRecord(reader, nil)
	if err != nil && !errors.Is(err, io.EOF) {
		return f, err
	}
	var header codexActivityRecord
	if json.Unmarshal(line, &header) != nil || header.Type != "session_meta" {
		return f, nil
	}
	meta := header.Payload
	if !native.ValidToken(meta.ID) {
		return f, nil
	}
	f.ID = meta.ID
	f.LedgerScope = f.ID
	if meta.ForkedFrom != f.ID && len(meta.ForkedFrom) <= 1024 {
		f.ParentID = meta.ForkedFrom // native thread ID, never a path to open
	}
	// In Codex 0.154+ a copied fork appends its own settings after the
	// inherited prefix, retaining the original owners on copied settings.
	// Older forks might only get their first such marker on a later resume.
	var major, minor int
	_, _ = fmt.Sscanf(meta.Version, "%d.%d", &major, &minor)
	checkOwner := f.ParentID != "" && meta.ForkStart == 0 && (major > 0 || minor >= 154)
	if len(meta.Cwd) <= 4096 && strings.IndexFunc(meta.Cwd, unicode.IsControl) < 0 {
		f.CWD = meta.Cwd
	}
	var meter codexActivityMeter
	var model, turn string
	var turnHash [sha256.Size]byte
	var seq, answers, samples int
	for !errors.Is(err, io.EOF) {
		if err := ctx.Err(); err != nil {
			return f, err
		}
		line, err = scan.ReadRecord(reader, line[:0])
		if err != nil && !errors.Is(err, io.EOF) {
			return f, err
		}
		var e codexActivityRecord
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		p := e.Payload
		if p.ThreadID != "" && p.ThreadID != f.ID {
			continue
		}
		if checkOwner && e.Type == "event_msg" && p.Type == "thread_settings_applied" && p.ThreadID == f.ID {
			// Keep the cumulative usage baseline, not the inherited work.
			// If the marker is absent the ledger can still match turn IDs.
			checkOwner = false
			f.Prompts, f.Messages, f.ParentID = nil, nil, ""
			model, turn, turnHash = "", "", [sha256.Size]byte{}
			seq, answers, samples, meter.last = 0, 0, 0, nil
			continue
		}
		if e.Type == "turn_context" || e.Type == "event_msg" && (p.Type == "task_started" || p.Type == "turn_started") {
			if p.TurnID == "" || p.TurnID != turn {
				model, answers, samples, meter.last = "", 0, 0, nil
				if p.TurnID != "" && len(p.TurnID) <= 1024 {
					turn, seq = p.TurnID, 0
					turnHash = sha256.Sum256([]byte(turn))
				} else {
					// Never attribute a turn with no reliable ID to its predecessor.
					turn, turnHash = "", [sha256.Size]byte{}
				}
			}
			if e.Type == "turn_context" && len(p.Model) <= 1024 {
				model = p.Model
			}
			continue
		}
		seq++
		stamp := e.Timestamp.UTC()
		day := session.ActivityDay(stamp.In(zone))
		inWindow := f.InWindow(day, start, today)
		if stamp.IsZero() || day > today {
			continue
		}
		// Inherited samples can establish a baseline, but are not new work.
		var usage *session.ActivityUsage
		switch {
		case e.Type == "token_usage_record":
			usage = meter.observe(p.Usage, p.ThreadUsage)
		case e.Type == "event_msg" && p.Type == "token_count":
			usage = meter.observe(p.Info.Last, p.Info.Total)
		}
		if !inWindow || e.Ordinal != nil && *e.Ordinal < max(meta.ForkStart, meta.AgentStart) ||
			meta.ForkedFrom != "" && stamp.Before(header.Timestamp) {
			continue
		}
		// The same turn can be copied into a fork. Use the original turn ID
		// where available and an append-stable position, never the prompt.
		key := session.ActivityKey{Stamp: stamp, Digest: sha256.Sum256([]byte("codex\x00" + cmp.Or(turn, f.ID) + "\x00" + strconv.Itoa(seq)))}
		// The fallback fingerprint for a Codex copy is its original turn,
		// not the rewritten timestamp, event ordering or conversation text.
		m := session.ActivityMessage{ActivitySample: session.ActivitySample{Key: key, Turn: turnHash, Day: day}}
		switch {
		case e.Type == "event_msg" && (p.Type == "user_message" || p.Type == "item_completed" && p.Item.Type == "UserMessage"):
			f.Prompts = append(f.Prompts, m.ActivitySample)
			continue
		case e.Type == "response_item":
			// Count the actual call, not its output or lifecycle notifications.
			switch p.Type {
			case "function_call", "custom_tool_call", "local_shell_call", "tool_search_call", "web_search_call", "image_generation_call":
				if day < today-1 {
					continue
				}
				m.Assistant, m.Calls = true, 1
			default:
				continue
			}
		case usage != nil:
			m.Assistant = true
			if day > today-session.TokenUsageDays {
				m.Usage = usage
			}
			samples++
			if samples > answers {
				m.Model = cmp.Or(p.Model, model)
			}
		case e.Type == "event_msg" && (p.Type == "agent_message" || p.Type == "item_completed" && p.Item.Type == "AgentMessage"):
			// Count unmetered answers too, but don't count both an answer and
			// its usage report as two responses, regardless of arrival order.
			m.Assistant = true
			answers++
			if answers > samples {
				m.Model = model
			}
		default:
			continue
		}
		if len(m.Model) > 1024 || strings.IndexFunc(m.Model, unicode.IsControl) >= 0 {
			m.Model = ""
		}
		if m.Keep(start, today) {
			f.Messages = append(f.Messages, m)
		}
	}
	return f, nil
}
