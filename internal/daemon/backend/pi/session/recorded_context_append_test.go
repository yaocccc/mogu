package session

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRecordedContextFirstDeclarationAppend(t *testing.T) {
	t.Parallel()
	const prefix = `{"type":"model_change","id":"m","provider":"test","modelId":"model"}
{"type":"message","id":"u","parentId":"m","message":{"role":"user","content":"keep"}}`
	const body = prefix + `
{"type":"message","id":"s","parentId":"u","message":{"role":"system","toolsAdded":[{"name":"find"}]}}
{"type":"message","id":"a","parentId":"s","message":{"role":"assistant","content":"more"}}`
	key := driver.NativeKey{Kind: "pi", ID: "n", Namespace: "second"}
	project := func(p shared.SnapshotPreparation, raw string, span driver.Span) shared.ProjectedSpan {
		t.Helper()
		rows, err := (SnapshotPreparation{Request: p}).PrepareSpans(t.Context(), Header{Type: "session", ID: key.ID}, "", strings.NewReader(raw), []driver.Span{span}, SpanOptions{Rich: true})
		require.NoError(t, err)
		require.NoError(t, rows[0].Err)
		return rows[0]
	}
	whole := shared.WholeRoutePreparation(key, nil)
	first := project(whole, prefix, driver.Span{})
	require.That(t, first.History.Through == "u" && first.RouteContext != nil && first.RouteContext.RecordedContext(key, "u") == nil)
	suffix := driver.Span{After: "u", Through: "a"}
	resume := shared.WholeRoutePreparation(key, first.RouteContext.WithoutRecorded())
	next := project(resume, body, suffix)
	got := next.RouteContext.RecordedContext(key, "a")
	require.That(t, got != nil && len(got.Tools) == 1 && got.Tools[0].Name == "find")
	require.That(t, got.Categories["user"] == 1 && got.Categories["assistant"] == 1 && len(next.Items) == 1 && next.Items[0].Text == "more")
	require.That(t, project(whole, body, suffix).RouteContext == nil)
	require.That(t, project(shared.TimelinePreparation(), body, suffix).RouteContext == nil)
	require.That(t, project(resume, strings.Replace(body, "keep", "edit", 1), suffix).RouteContext == nil)
	require.That(t, project(resume, strings.Replace(body, `"name":"find"`, `"name":false`, 1), suffix).RouteContext == nil)
}

func TestRecordedContextLegacyCompactionAppend(t *testing.T) {
	t.Parallel()
	const base = `{"type":"message","id":"s","message":{"role":"system","toolsAdded":[{"name":"old"}]}}
{"type":"message","id":"u","parentId":"s","message":{"role":"user","content":"keep"}}`
	const compacted = base + `
{"type":"compaction","id":"c","parentId":"u","firstKeptEntryId":"u","summary":"done"}
{"type":"message","id":"a","parentId":"c","message":{"role":"assistant","content":"okay"}}`
	const body = compacted + `
{"type":"message","id":"n","parentId":"a","message":{"role":"system","toolsAdded":[{"name":"new"}]}}
{"type":"message","id":"b","parentId":"n","message":{"role":"assistant","content":"more"}}`
	key := driver.NativeKey{Kind: "pi", ID: "n", Namespace: "second"}
	project := func(prev *shared.RouteContext, raw, after string) *shared.RouteContext {
		t.Helper()
		p := shared.WholeRoutePreparation(key, prev.WithoutRecorded())
		rows, err := (SnapshotPreparation{Request: p}).PrepareSpans(t.Context(), Header{Type: "session", ID: key.ID}, "", strings.NewReader(raw), []driver.Span{{After: after}}, SpanOptions{Rich: true})
		require.NoError(t, err)
		require.NoError(t, rows[0].Err)
		return rows[0].RouteContext
	}
	old := project(nil, base, "")
	want := project(nil, body, "").RecordedContext(key, "b")
	require.That(t, want != nil && len(want.Tools) == 1 && want.Tools[0].Name == "new" && want.Categories["user"] == 1)
	for _, prefix := range []*shared.RouteContext{project(nil, compacted, ""), project(old, compacted, "u")} {
		require.That(t, prefix != nil && prefix.RecordedContext(key, "a") == nil)
		got := project(prefix, body, "a").RecordedContext(key, "b")
		require.That(t, reflect.DeepEqual(got, want))
		require.That(t, project(prefix, strings.Replace(body, "keep", "edit", 1), "a") == nil)
	}
	for _, bad := range []string{
		strings.Replace(compacted, `"firstKeptEntryId":"u"`, `"firstKeptEntryId":"missing"`, 1),
		strings.Replace(compacted, `"summary"`, `"systemMessage":false,"summary"`, 1),
		compacted + "\n" + `{"type":"message","id":"bad","parentId":"a","message":{"role":"system","toolsAdded":[{"name":false}]}}`,
	} {
		require.That(t, project(old, bad, "u") == nil && project(nil, bad, "") == nil)
	}
}

func TestRecordedContextPrefixRetry(t *testing.T) {
	t.Parallel()
	const prefix = `{"type":"message","id":"s","message":{"role":"system","content":"instructions"}}
{"type":"message","id":"summary","parentId":"s","message":{"role":"branchSummary","summary":"long summary"}}
{"type":"message","id":"u","parentId":"summary","message":{"role":"user","content":"keep"}}`
	const body = prefix + `
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"more"}}`
	key := driver.NativeKey{Kind: "pi", ID: "n", Namespace: "second"}
	project := func(previous *shared.RouteContext, raw string, span driver.Span) shared.ProjectedSpan {
		t.Helper()
		p := shared.WholeRoutePreparation(key, previous)
		rows, err := (SnapshotPreparation{Request: p}).PrepareSpans(t.Context(), Header{Type: "session", ID: key.ID}, "", strings.NewReader(raw), []driver.Span{span}, SpanOptions{Rich: true})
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
