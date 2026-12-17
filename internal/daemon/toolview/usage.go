package toolview

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

func (c *compiler) usage(u *node) {
	if u == nil || !c.fields(u, "each index", "batch live final") {
		return
	}
	c.path(u.get("each"), 0)
	c.path(u.get("index"), 1)
	for _, p := range choices(u.get("batch")) {
		c.path(p, 0)
	}
	live, final := u.get("live"), u.get("final")
	if live == nil && final == nil {
		c.fail("expected live or final usage")
	}
	if live != nil && c.fields(live, "input output turns", "") {
		for _, p := range live.obj {
			c.path(p, 1)
		}
	}
	if final != nil && c.fields(final, "when usage", "model at") {
		c.condition(final.get("when"), 1)
		for _, key := range []string{"usage", "model", "at"} {
			for _, p := range choices(final.get(key)) {
				c.path(p, 1)
			}
		}
	}
}

func choices(n *node) []*node {
	if n == nil {
		return nil
	}
	if n.list != nil {
		return n.list
	}
	return []*node{n}
}

const (
	maxUsageTokens  = 1_000_000_000
	maxUsageTurns   = 1_000_000
	maxUsageRecords = 256 // live and final combined
	maxUsageModel   = 256 // bytes
	maxUsageBytes   = 64 << 10
	maxUsageTime    = 253402300799999 // last millisecond of year 9999 UTC
)

// Missing or invalid live counters read as zero. Parse integers directly so
// exponents, fractional values and lossy float conversions cannot set totals.
func liveCount(n *node, limit int64) float64 {
	i, ok := n.integer()
	if !ok || i < 0 || i > limit {
		return 0
	}
	return float64(i)
}

type Live struct {
	ID                   string
	Input, Output, Turns float64
}

type Final struct {
	ID, Model string
	At        int64 // Unix milliseconds, zero means use the containing entry
	Turns     int
	Usage     json.RawMessage
}

func (e *evaluation) firstString(paths, row *node) string {
	for _, p := range choices(paths) {
		if v := e.lookup(p, row).str(); v != "" && e.spend(len(v)) {
			return v
		}
	}
	return ""
}

// Usage projects snapshots, not deltas. Ordering, deduplication, and converting
// native usage into session totals are the caller's responsibility.
func (r *Registry) Usage(driver, name, callID string, details json.RawMessage) (live []Live, final []Final) {
	t := r.lookup(driver, name)
	if t == nil {
		return nil, nil
	}
	u := t.root.get("usage")
	if u == nil {
		return nil, nil
	}
	e := t.start(nil, details)
	if e == nil {
		return nil, nil
	}
	// Charge raw output before copying it, then check the encoded projection
	// including repeated IDs, JSON framing and escaping. Never return a prefix.
	e.remaining = maxUsageBytes
	batch := e.firstString(u.get("batch"), nil)
	resumable := batch != ""
	if !resumable {
		batch = callID
	}
	if batch == "" || len(batch) > 4096 || strings.IndexFunc(batch, unsafeRune) >= 0 {
		return nil, nil
	}
	for _, row := range e.lookup(u.get("each"), nil).items() {
		if !e.spend(len(batch)) {
			break
		}
		index := e.lookup(u.get("index"), row)
		i, ok := index.integer()
		if index != nil && (!ok || i < 0 || int64(int(i)) != i) {
			continue
		}
		id := batch + ":" + strconv.FormatInt(i, 10)
		if l := u.get("live"); l != nil {
			input := liveCount(e.lookup(l.get("input"), row), maxUsageTokens)
			output := liveCount(e.lookup(l.get("output"), row), maxUsageTokens)
			turns := liveCount(e.lookup(l.get("turns"), row), maxUsageTurns)
			e.remaining -= len(id)
			live = append(live, Live{id, input, output, turns})
		}
		if f := u.get("final"); f != nil && ok && e.matches(f.get("when"), row) {
			if record, valid := e.final(f, row, resumable); valid {
				record.ID = id
				e.remaining -= len(id)
				final = append(final, record)
			}
		}
		if len(live)+len(final) > maxUsageRecords || !e.ok() {
			return nil, nil
		}
	}
	if !e.ok() || len(live)+len(final) == 0 {
		return nil, nil
	}
	data, err := json.Marshal(struct {
		Live  []Live
		Final []Final
	}{live, final})
	if err != nil || len(data) > maxUsageBytes {
		return nil, nil
	}
	return live, final
}

func (e *evaluation) final(f, row *node, resumable bool) (Final, bool) {
	var result Final
	for _, p := range choices(f.get("at")) {
		if at, ok := e.lookup(p, row).integer(); ok && at > 0 && at <= maxUsageTime {
			result.At = at
			break
		}
	}
	// Repeated reports of the same batch need a stable time. A standalone
	// call can instead inherit its entry time.
	if resumable && result.At == 0 {
		return Final{}, false
	}
	for i, p := range choices(f.get("usage")) {
		n := e.lookup(p, row)
		if n == nil {
			continue
		}
		var stats struct {
			Turns                                int32
			Input, Output, CacheRead, CacheWrite int64
		}
		if n.obj == nil || !e.spend(len(n.raw)) || json.Unmarshal(n.raw, &stats) != nil ||
			stats.Turns < 0 || stats.Turns > maxUsageTurns ||
			min(stats.Input, stats.Output, stats.CacheRead, stats.CacheWrite) < 0 ||
			max(stats.Input, stats.Output, stats.CacheRead, stats.CacheWrite) > maxUsageTokens {
			return Final{}, false
		}
		// A fallback can be a preflight progress counter initialized to zero.
		if i > 0 && stats.Turns == 0 && max(stats.Input, stats.Output, stats.CacheRead, stats.CacheWrite) <= 0 {
			return Final{}, false
		}
		model := e.firstString(f.get("model"), row)
		if _, name, ok := strings.Cut(model, "/"); ok {
			model = name
		}
		e.remaining -= len(n.raw) + len(model)
		if len(model) > maxUsageModel || !e.ok() {
			e.remaining = -1
			return Final{}, false
		}
		result.Turns = int(stats.Turns)
		result.Usage = bytes.Clone(n.raw)
		result.Model = strings.Clone(clean(model))
		return result, true
	}
	return Final{}, false
}
