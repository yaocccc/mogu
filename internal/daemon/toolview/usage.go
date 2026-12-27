package toolview

import (
	"encoding/json"
	"strconv"
	"strings"
)

func (c *compiler) usage(u *node) {
	c.path(u.get("each"), 0)
	c.path(u.get("index"), 1)
	for _, p := range choices(u.get("batch")) {
		c.path(p, 0)
	}
	if live := u.get("live"); c.fields(live, "input output turns", "") {
		for _, p := range live.obj {
			c.path(p, 1)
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
	maxUsageRecords = 256
	maxUsageBytes   = 64 << 10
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

func (e *evaluation) firstString(paths *node) string {
	for _, p := range choices(paths) {
		if v := e.lookup(p, nil).str(); v != "" && e.spend(len(v)) {
			return v
		}
	}
	return ""
}

// Usage projects live snapshots, not deltas. The caller handles ordering
// and deduplication.
func (r *Registry) Usage(driver, name, callID string, details json.RawMessage) []Live {
	t := r.lookupUsage(driver, name)
	if t == nil {
		return nil
	}
	u := t.root
	e := t.start(nil, details)
	if e == nil {
		return nil
	}
	e.remaining = maxUsageBytes
	batch := e.firstString(u.get("batch"))
	if batch == "" {
		batch = callID
	}
	if batch == "" || len(batch) > 4096 || strings.IndexFunc(batch, unsafeRune) >= 0 {
		return nil
	}
	l := u.get("live")
	var live []Live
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
		input := liveCount(e.lookup(l.get("input"), row), maxUsageTokens)
		output := liveCount(e.lookup(l.get("output"), row), maxUsageTokens)
		turns := liveCount(e.lookup(l.get("turns"), row), maxUsageTurns)
		e.remaining -= len(id)
		if len(live) >= maxUsageRecords || !e.ok() {
			return nil
		}
		live = append(live, Live{id, input, output, turns})
	}
	// Include JSON framing and escaping in the budget. Never return a prefix.
	if !e.ok() || len(live) == 0 || !fits(live, maxUsageBytes) {
		return nil
	}
	return live
}
