package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

// The published projection is immutable. Keep identity and generation fences
// separate from the data: none of these identifiers are plugin fields.
type sessionStamp struct {
	client                  *rpc.Client
	writer                  *execution.Session
	key                     driver.NativeKey
	segment, file, logical  string
	revision, rev, timeline uint64
	partial                 bool
	recorded                *driver.ContextBreakdown
}

type sessionRead struct {
	stamp sessionStamp
	snap  proto.Snapshot
}

// Actor only. Read the owner of the displayed history, never the next route.
func (h *handle) sessionReadContext(ctx context.Context, p *peer, epoch uint64) sessionRead {
	s := h.snapshot
	m, r := s.Meta, &h.routes
	// An unbound legacy file would require a fresh header probe in
	// handleAccess. Only a reserved draft has in-memory authority for it.
	if h.logicalID == "" && h.creation == nil && h.s.index != nil {
		return sessionRead{}
	}
	if !h.pluginReadable(ctx, p, epoch) || s.Revision == 0 || s.ItemBase != 0 || m.Session != h.id ||
		m.BindingEpoch != epoch || m.Phase != h.phase || m.NativeID != h.state.ID || m.LogicalID != h.logicalID ||
		m.Source != h.source || m.Availability != h.availability || m.Availability != "" && m.Availability != "available" {
		return sessionRead{}
	}
	switch h.phase {
	case proto.PhaseCold:
		if h.client != nil || r.writer != nil {
			return sessionRead{}
		}
	case proto.PhaseLive:
		if (h.client == nil) == (r.writer == nil) { // exactly one writer
			return sessionRead{}
		}
	default:
		return sessionRead{}
	}
	b := sessionStamp{client: h.client, writer: r.writer, file: h.file, logical: h.logicalID,
		revision: s.Revision, rev: h.rev, timeline: r.timelineVersion}
	// Bounded streams may omit entire updates or carry placeholder arguments.
	b.partial = r.historyGap || r.stream.turn != "" || r.reading
	switch {
	case h.segmented():
		b.key, b.segment = r.displayKey, r.displaySegment
		if b.segment == "" || b.key.ID == "" {
			return sessionRead{}
		}
	case h.usesController():
		b.partial = b.partial || h.piRoutePending != 0 || len(s.Items) > r.stableN
		b.key = h.coldMember.Key
		if b.key.ID == "" || b.key.ID != m.NativeID {
			return sessionRead{}
		}
		// Pi's agent_start and its prompt receipt can arrive in either
		// order, both before any display change. Fence publication, not the
		// private prefix needed for the next verified history append.
		if b.key.Kind == "pi" && r.writer != nil {
			b.partial = b.partial || r.unkeyedStarted || len(r.turns[""]) > 0 ||
				r.sending != nil && r.sending.op.State == "send_attempting" ||
				r.acceptedDebt != nil && !pi.PromptHandled(r.acceptedDebt.receipt)
		}
		if !b.partial && len(s.Items) == r.stableN && h.client == nil && h.wholePiRoute(b.key) {
			b.recorded = h.routeContext.RecordedContext(b.key, r.tail)
		}
	default: // Legacy file handles belong to Pi, including cold previews.
		if m.File != h.file || h.file == "" {
			return sessionRead{}
		}
		// Even a current get_entries can precede the end of a run or compaction.
		b.partial = h.piHistoryGap || h.runActive()
		b.key = driver.NativeKey{Kind: "pi", ID: m.NativeID}
		// Only use the native branch held by this file owner. A refresh can
		// replace declarations without changing the visible revision.
		if m.NativeID != "" && h.state.File == h.file && h.creation == nil && r.writer == nil &&
			!b.partial && !h.skipEntries && !r.historyGap {
			b.recorded = h.state.RecordedContext()
		}
	}
	if h.client != nil && b.key.Kind != "pi" {
		return sessionRead{}
	}
	if w := r.writer; w != nil && w.Source() != (driver.Source{Key: b.key, Epoch: epoch}) {
		return sessionRead{}
	}
	return sessionRead{b, h.captureSnapshot()}
}

func (h *handle) pluginSession(ctx context.Context, p *peer, epoch uint64, source plugin.SnapshotSource) (json.RawMessage, string) {
	ctx, cancel := context.WithTimeout(ctx, pluginReadBudget)
	defer cancel()
	capture := func() sessionRead {
		r := h.sessionReadContext(ctx, p, epoch)
		if source != plugin.SnapshotContext {
			r.stamp.recorded = nil
		}
		return r
	}
	before, ok := capturePlugin(ctx, h, capture)
	if !ok || before.snap.Revision == 0 || p.ctx.Err() != nil {
		return nil, "unavailable"
	}
	raw, err := before.aggregate(ctx)
	if err != nil || ctx.Err() != nil {
		return nil, "unavailable"
	}
	after, ok := capturePlugin(ctx, h, capture)
	if !ok || after.stamp != before.stamp || h.s.lookupHandle(h.id) != h || p.ctx.Err() != nil || ctx.Err() != nil {
		return nil, "unavailable"
	}
	return raw, ""
}

type blockCount struct {
	Count  int `json:"count"`
	Tokens int `json:"tokens"`
}

type sessionTool struct {
	blockCount
	Name    string `json:"name,omitempty"`
	Errors  int    `json:"errors"`
	Running int    `json:"running"`
}

type sessionStats struct {
	Driver         string                   `json:"driver,omitempty"`
	Phase          proto.Phase              `json:"phase"`
	Model          string                   `json:"model,omitempty"`
	UsedTokens     *int                     `json:"usedTokens,omitempty"`
	ContextWindow  int                      `json:"contextWindow,omitempty"`
	ContextPercent *float64                 `json:"contextPercent,omitempty"`
	CacheRead      int                      `json:"cacheRead,omitempty"`
	CacheWrite     int                      `json:"cacheWrite,omitempty"`
	Partial        bool                     `json:"partial,omitempty"`
	Groups         map[string]*blockCount   `json:"groups"`
	Tools          []*sessionTool           `json:"tools"`
	Recorded       *driver.ContextBreakdown `json:"recorded,omitempty"`
}

var sessionIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]*$`)

func sessionLabel(s string) string {
	if len(s) > 96 || !sessionIdentifier.MatchString(s) || driver.PrivateText(s) {
		return ""
	}
	return s
}

func (s *sessionStats) add(b *blockCount, tokens int) {
	b.Count++
	if tokens > math.MaxInt-b.Tokens {
		s.Partial = true
		b.Tokens = math.MaxInt
	} else {
		b.Tokens += tokens
	}
}

func (r sessionRead) aggregate(ctx context.Context) (json.RawMessage, error) {
	m := r.snap.Meta
	stats := m.Stats
	out := sessionStats{
		Driver: sessionLabel(r.stamp.key.Kind), Phase: m.Phase, Model: sessionLabel(m.Model.ID),
		ContextWindow: cmp.Or(max(0, stats.ContextWindow), max(0, m.Model.ContextWindow)),
		CacheRead:     max(0, stats.CacheRead), CacheWrite: max(0, stats.CacheWrite), Partial: r.stamp.partial,
		Groups: map[string]*blockCount{"user": {}, "assistant": {}, "thinking": {}, "tool": {}, "other": {}},
		Tools:  []*sessionTool{}, Recorded: r.stamp.recorded,
	}
	if n := stats.ContextTokens; n != nil && *n >= 0 {
		out.UsedTokens = n
	}
	if p := stats.ContextPercent; p != nil && *p >= 0 && !math.IsInf(*p, 0) {
		out.ContextPercent = p
	}

	// Newest first; ties retain that order. Budget only payloads that need
	// estimation, never decode arguments or visit Details and images.
	tools := make(map[string]*sessionTool)
	budget, names := 8<<20, 0
	items := r.snap.Items
	if len(items) > 8192 {
		out.Partial = true
		items = items[len(items)-8192:]
	}
	for _, v := range slices.Backward(items) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if v.SegmentID != r.stamp.segment {
			out.Partial = true
			out.Recorded = nil
			break // only the displayed, contiguous suffix of a legacy timeline
		}
		if v.HistoryGap != "" || v.Role == "history_gap" {
			out.Partial = true
			out.Recorded = nil
			continue
		}
		if v.DeferredBytes != 0 || v.ToolSummary {
			out.Partial = true
			continue
		}
		role := v.Role
		switch role {
		case "assistant":
			if v.Thinking != "" {
				role = "thinking"
			}
		case "user", "thinking", "tool":
		default:
			role = "other"
		}
		tokens := v.EstimatedTokens
		if tokens <= 0 {
			args := 0
			if role == "tool" && !bytes.Equal(v.Arguments, []byte("[]")) {
				args = len(v.Arguments)
			}
			if args > budget || len(v.Text) > budget-args || len(v.Thinking) > budget-args-len(v.Text) {
				out.Partial = true
				break
			}
			budget -= args + len(v.Text) + len(v.Thinking)
			tokens = (utf8.RuneCountInString(v.Text) + utf8.RuneCountInString(v.Thinking) + args + 3) / 4
		}
		out.add(out.Groups[role], tokens)
		if role != "tool" {
			continue
		}
		name := sessionLabel(v.ToolName)
		if name == "" {
			out.Partial = true
		} else if tools[name] == nil {
			if names == 64 {
				out.Partial = true
				name = ""
			} else {
				names++
			}
		}
		t := tools[name]
		if t == nil {
			t = &sessionTool{Name: name}
			tools[name] = t
			out.Tools = append(out.Tools, t)
		}
		out.add(&t.blockCount, tokens)
		if v.Error {
			t.Errors++
		}
		if v.Running {
			t.Running++
		}
	}
	slices.SortStableFunc(out.Tools, func(a, b *sessionTool) int { return cmp.Compare(b.Tokens, a.Tokens) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if out.Recorded == nil {
		return json.Marshal(out)
	}
	// Internal Lua JSON only. HTML escaping 64 × 512 bytes of public
	// descriptions could otherwise exceed the 128 KiB snapshot limit.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
