package session

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRecordedContextCheckpointPreview(t *testing.T) {
	t.Parallel()
	const lines = `{"type":"message","id":"u","message":{"role":"user","content":"original text"}}
{"type":"compaction","id":"c","parentId":"u","firstKeptEntryId":"u","summary":"four","systemMessage":{"role":"system","sections":{"skills":"four"},"toolsAdded":[{"name":"read","description":"Open a file"}]}}
{"type":"context_edit","id":"e","parentId":"c","targetId":"u","replacement":{"content":"new"}}
{"type":"custom_message","id":"m","parentId":"e","content":"extension"}
`
	header := Header{Type: "session", ID: "saved"}
	key := driver.NativeKey{Kind: "pi", ID: header.ID}
	for _, prep := range []shared.SnapshotPreparation{shared.TimelinePreparation(), shared.WholeRoutePreparation(key, nil)} {
		rows, err := (SnapshotPreparation{Request: prep}).PrepareSpans(t.Context(), header, "", strings.NewReader(lines), []driver.Span{{}}, SpanOptions{Rich: true})
		require.NoError(t, err)
		require.That(t, rows[0].Err == nil && rows[0].Items[0].Text == "original text")
		if prep.WholeRoute() == nil {
			require.That(t, rows[0].RouteContext == nil)
		} else {
			got := rows[0].RouteContext.RecordedContext(key, "m")
			require.Thatf(t, got != nil && !got.Partial && got.Categories["skills"] == 1 && got.Categories["user"] == 1 && got.Categories["compacted"] == 1 && got.Categories["extensions"] == 3 && len(got.Tools) == 1, "checkpoint: %+v", got)
		}
	}
}

func TestRecordedContextWholeRouteSpan(t *testing.T) {
	t.Parallel()
	const body = `{"type":"message","id":"s","message":{"role":"system","toolsAdded":[{"name":"find","description":"Search files"}]}}
{"type":"message","id":"u","parentId":"s","message":{"role":"user","content":"keep"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"more"}}
{"type":"message","id":"side","parentId":"u","message":{"role":"system","toolsRemoved":[{"name":"find"}]}}`
	key := driver.NativeKey{Kind: "pi", ID: "n", Namespace: "second"}
	header := Header{Type: "session", ID: key.ID}
	project := func(p shared.SnapshotPreparation, raw string, span driver.Span) shared.ProjectedSpan {
		t.Helper()
		rows, err := (SnapshotPreparation{Request: p}).PrepareSpans(t.Context(), header, "", strings.NewReader(raw), []driver.Span{span}, SpanOptions{Rich: true})
		require.NoError(t, err)
		return rows[0]
	}
	whole := shared.WholeRoutePreparation(key, nil)
	start := project(whole, body, driver.Span{Through: "u"})
	first := start.RouteContext.RecordedContext(key, "u")
	require.That(t, first != nil && len(first.Tools) == 1 && first.Categories["assistant"] == 0)
	suffix := driver.Span{After: "u", Through: "a"}
	appendToStart := shared.WholeRoutePreparation(key, start.RouteContext)
	next := project(appendToStart, body, suffix)
	got := next.RouteContext.RecordedContext(key, "a")
	require.That(t, got != nil && len(got.Tools) == 1 && got.Categories["assistant"] == 1 && got.Categories["user"] == 1)
	require.That(t, next.RouteContext.RecordedContext(key, "u") == nil && first.Categories["assistant"] == 0)
	plain := project(shared.TimelinePreparation(), body, suffix)
	next.RouteContext = nil
	require.That(t, reflect.DeepEqual(plain, next) && len(next.Items) == 1 && next.Items[0].Text == "more")
	side := project(whole, body, driver.Span{})
	branch := side.RouteContext.RecordedContext(key, "side")
	require.That(t, branch != nil && len(branch.Tools) == 0 && branch.Categories["assistant"] == 0)
	require.That(t, project(shared.TimelinePreparation(), body, driver.Span{}).RouteContext == nil)
	require.That(t, project(whole, body, suffix).RouteContext == nil)
	other := key
	other.Namespace = "different"
	require.That(t, project(shared.WholeRoutePreparation(other, start.RouteContext), body, suffix).RouteContext == nil)
	other.Kind = "codex"
	require.That(t, project(shared.WholeRoutePreparation(other, nil), body, driver.Span{}).RouteContext == nil)
	other = key
	other.ID = "other"
	require.That(t, project(shared.WholeRoutePreparation(other, nil), body, driver.Span{}).RouteContext == nil)
	for _, raw := range []string{
		strings.Replace(body, "Search files", "Changed", 1),
		strings.Replace(body, `"message":{"role":"user","content":"keep"}`, `"message":false`, 1),
	} {
		row := project(appendToStart, raw, suffix)
		require.That(t, row.RouteContext == nil && row.Err == nil && len(row.Items) == 1 && row.Items[0].Text == "more")
	}
	bad := project(appendToStart, body, driver.Span{After: "u", Through: "s"})
	require.That(t, bad.Err == driver.ErrHistory && bad.RouteContext == nil)
}

func TestRecordedContextFallback(t *testing.T) {
	t.Parallel()
	require.That(t, contextByteLimit == 8<<20 && contextEntryLimit == 8192)
	maxBytes, maxEntries := 64<<10, 128
	if os.Getenv("MOGU_STRESS") == "1" {
		maxBytes, maxEntries = contextByteLimit, contextEntryLimit
	}
	const user = `{"type":"message","id":"u","message":{"role":"user","content":"keep"}}`
	const system = `,{"type":"message","id":"s","parentId":"u","message":{"role":"system","toolsAdded":[{"name":"old","description":"Stale"}]}}`
	check := func(entries string) {
		t.Helper()
		key := driver.NativeKey{Kind: "pi", ID: "n"}
		body := strings.ReplaceAll(entries, `,{"type":`, "\n"+`{"type":`)
		rows, err := (SnapshotPreparation{Request: shared.WholeRoutePreparation(key, nil)}).PrepareSpans(t.Context(), Header{Type: "session", ID: key.ID}, "", strings.NewReader(body), []driver.Span{{}}, SpanOptions{Rich: true, maxContextBytes: maxBytes, maxContextEntries: maxEntries})
		require.NoError(t, err)
		row := rows[0]
		require.That(t, row.Err == nil && row.Items[0].Text == "keep")
		require.That(t, row.RouteContext.RecordedContext(key, row.History.Through) == nil)
		require.That(t, (row.RouteContext != nil) == (entries == user), "only the undeclared prefix may continue")
	}
	check(user)
	check(user + system + `,{"type":"message","id":"bad","parentId":"s","message":{"role":"system","toolsRemoved":[{"name":1}]}}`)
	check(user + system + `,{"type":"compaction","id":"bad","parentId":"s","firstKeptEntryId":false,"systemMessage":[1],"content":false,"replacement":123}`)
	check(user + system + `,{"type":"context_edit","id":"big","parentId":"s","targetId":"u","replacement":{"content":"` + strings.Repeat("x", maxBytes) + `"}}`)
	var entries strings.Builder
	entries.WriteString(user + system)
	parent := "s"
	for i := range maxEntries - 1 {
		fmt.Fprintf(&entries, `,{"type":"label","id":"%d","parentId":"%s"}`, i, parent)
		parent = fmt.Sprint(i)
	}
	check(entries.String())
}
