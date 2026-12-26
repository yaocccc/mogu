package session

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWholeRouteColdStats(t *testing.T) {
	t.Parallel()
	key := driver.NativeKey{Kind: "pi", ID: "native"}
	header := Header{Type: "session", ID: key.ID}
	project := func(p shared.SnapshotPreparation, body string, span driver.Span) shared.ProjectedSpan {
		t.Helper()
		rows, err := (SnapshotPreparation{Request: p}).PrepareSpans(t.Context(), header, "", strings.NewReader(body), []driver.Span{span}, SpanOptions{Rich: true})
		require.NoError(t, err)
		return rows[0]
	}
	const user = `{"type":"message","id":"u","message":{"role":"user","content":"question"}}`
	const body = user + `
{"type":"message","id":"side","parentId":"u","message":{"role":"assistant","content":"inactive","usage":{"input":20,"cost":{"total":0.25}}}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"reply","provider":"test","model":"past","usage":{"input":10,"output":2,"totalTokens":15,"cost":{"total":0.5}}}}`
	whole := shared.WholeRoutePreparation(key, nil)
	got := project(whole, body, driver.Span{})
	// Native totals include other branches, but the displayed items and
	// current context measurement come only from the active branch.
	require.That(t, len(got.Items) == 2 && got.Items[1].Text == "reply", got.Items)
	require.That(t, got.Model == (ModelInfo{}), "usage promoted a past answer to a model selection", got.Model)
	s := got.Stats
	require.That(t, s.TotalMessages == 3 && s.UserMessages == 1 && s.AssistantMessages == 2 && s.Input == 30 && s.Output == 2 && s.Total == 32 && s.HasCost && s.Cost == 0.75, s)
	require.That(t, s.ContextTokens != nil && *s.ContextTokens == 15 && s.ContextWindow == 0 && s.ContextPercent == nil, s)

	before := project(whole, user, driver.Span{})
	require.That(t, before.Stats == (Stats{UserMessages: 1, TotalMessages: 1}), before.Stats)
	const zeroCost = user + `
{"type":"usage","id":"bill","parentId":"u","usage":{"cost":{"total":0}}}`
	require.That(t, project(whole, zeroCost, driver.Span{}).Stats.HasCost, "lost an explicit native zero cost")

	suffix := shared.WholeRoutePreparation(key, before.RoutePrefix())
	require.That(t, project(suffix, body, driver.Span{After: "u"}).Stats == (Stats{}), "suffix carried totals")
	require.That(t, project(whole, body, driver.Span{Through: "u"}).Stats == (Stats{}), "sealed interval carried totals")
	require.That(t, project(shared.TimelinePreparation(), body, driver.Span{}).Stats == (Stats{}), "timeline carried totals")
}
