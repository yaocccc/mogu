package session

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRecordedContextFirstDeclarationAppend(t *testing.T) {
	const prefix = `{"type":"model_change","id":"m","provider":"test","modelId":"model"}
{"type":"message","id":"u","parentId":"m","message":{"role":"user","content":"keep"}}`
	const body = prefix + `
{"type":"message","id":"s","parentId":"u","message":{"role":"system","toolsAdded":[{"name":"find"}]}}
{"type":"message","id":"a","parentId":"s","message":{"role":"assistant","content":"more"}}`
	key := driver.NativeKey{Kind: "pi", ID: "n", Namespace: "second"}
	project := func(p SnapshotPreparation, raw string, span driver.Span) ProjectedSpan {
		t.Helper()
		rows, err := p.PrepareSpans(t.Context(), Header{Type: "session", ID: key.ID}, "", strings.NewReader(raw), []driver.Span{span}, SpanOptions{Rich: true})
		require.NoError(t, err)
		require.NoError(t, rows[0].Err)
		return rows[0]
	}
	whole := WholeRoutePreparation(key, nil)
	first := project(whole, prefix, driver.Span{})
	require.That(t, first.History.Through == "u" && first.RouteContext != nil && first.RouteContext.RecordedContext(key, "u") == nil)
	suffix := driver.Span{After: "u", Through: "a"}
	resume := WholeRoutePreparation(key, first.RouteContext.WithoutRecorded())
	next := project(resume, body, suffix)
	got := next.RouteContext.RecordedContext(key, "a")
	require.That(t, got != nil && len(got.Tools) == 1 && got.Tools[0].Name == "find")
	require.That(t, got.Categories["user"] == 1 && got.Categories["assistant"] == 1 && len(next.Items) == 1 && next.Items[0].Text == "more")
	require.That(t, project(whole, body, suffix).RouteContext == nil)
	require.That(t, project(TimelinePreparation(), body, suffix).RouteContext == nil)
	require.That(t, project(resume, strings.Replace(body, "keep", "edit", 1), suffix).RouteContext == nil)
	require.That(t, project(resume, strings.Replace(body, `"name":"find"`, `"name":false`, 1), suffix).RouteContext == nil)
}

func TestRecordedContextPrefixRetry(t *testing.T) {
	const prefix = `{"type":"message","id":"s","message":{"role":"system","content":"instructions"}}
{"type":"message","id":"summary","parentId":"s","message":{"role":"branchSummary","summary":"long summary"}}
{"type":"message","id":"u","parentId":"summary","message":{"role":"user","content":"keep"}}`
	const body = prefix + `
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"more"}}`
	key := driver.NativeKey{Kind: "pi", ID: "n", Namespace: "second"}
	project := func(previous *RouteContext, raw string, span driver.Span) ProjectedSpan {
		t.Helper()
		p := WholeRoutePreparation(key, previous)
		rows, err := p.PrepareSpans(t.Context(), Header{Type: "session", ID: key.ID}, "", strings.NewReader(raw), []driver.Span{span}, SpanOptions{Rich: true})
		require.NoError(t, err)
		return rows[0]
	}
	first := project(nil, prefix, driver.Span{}).RouteContext
	old := first.RecordedContext(key, "u")
	require.That(t, old != nil && old.Categories["compacted"] == 3)
	retry := first.WithoutRecorded()
	suffix := driver.Span{After: "u", Through: "a"}
	failed := project(retry, prefix, suffix)
	require.That(t, failed.Err == driver.ErrHistory && failed.RouteContext == nil)
	require.That(t, retry.RecordedContext(key, "u") == nil && first.RecordedContext(key, "u") == old)
	require.That(t, project(retry, strings.Replace(body, "long summary", "other", 1), suffix).RouteContext == nil)
	next := project(retry, body, suffix)
	require.NoError(t, next.Err)
	got := next.RouteContext.RecordedContext(key, "a")
	require.That(t, got != nil && got.Categories["compacted"] == 3 && got.Categories["user"] == 1 && got.Categories["assistant"] == 1)
	require.That(t, retry.RecordedContext(key, "u") == nil && old.Categories["assistant"] == 0)
}
