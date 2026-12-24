package session

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func recordedContext(s *State) *driver.ContextBreakdown {
	c := s.entriesCache
	if c == nil || c.leaf != s.leaf || (c.id != "" && c.id != s.ID) || (c.file != "" && c.file != s.File) {
		return nil
	}
	return c.context
}

func TestRecordedContextPreparedBranch(t *testing.T) {
	lines := []string{
		`{"type":"message","id":"root","message":{"role":"system","sections":{"project_context":"private!"},"toolsAdded":[{"name":"find","description":"Search files","parameters":{"private_schema":"private"}}]}}`,
		`{"type":"message","id":"u","parentId":"root","message":{"role":"user","content":"private!"}}`,
		`{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":[{"type":"thinking","thinking":"private!"},{"type":"text","text":"private!"},{"type":"toolCall","id":"privateID","name":"find","arguments":{"path":"/private"}}]}}`,
		`{"type":"message","id":"result","parentId":"a","message":{"role":"toolResult","toolCallId":"privateID","content":[{"type":"text","text":"private!"}]}}`,
		`{"type":"message","id":"side","parentId":"u","message":{"role":"system","toolsRemoved":[{"name":"find"}],"toolsAdded":[{"name":"list","description":"List files"}]}}`,
	}
	raw := func(leaf string) json.RawMessage {
		return json.RawMessage(`{"entries":[` + strings.Join(lines, ",") + `],"leafId":"` + leaf + `"}`)
	}
	var s State
	require.That(t, recordedContext(&s) == nil, "empty state reported context")
	p, err := s.SnapshotPreparation().Prepare(nil, raw("result"), nil)
	require.NoError(t, err)
	require.That(t, recordedContext(&s) == nil, "unapplied context published")
	s.ApplySnapshot(p)
	got := recordedContext(&s)
	require.Thatf(t, got != nil && !(got.Partial) && len(got.Tools) == 1 && got.Tools[0].Name == "find" && got.Tools[0].Description == "Search files", "wrong declarations: %+v", got)
	want := map[string]int{"user": 2, "assistant": 2, "thinking": 2, "instructions": 2, "calls": 6, "output": 2, "tools": got.Tools[0].Tokens}
	require.Thatf(t, maps.Equal(got.Categories, want), "got %v, want %v", got.Categories, want)
	public, err := json.Marshal(got)
	require.NoError(t, err)
	require.That(t, !(strings.Contains(string(public), "private")) && !(strings.Contains(string(public), "path")), "context leaked private data")
	require.NoError(t, s.LoadEntries(raw("result")))
	require.That(t, recordedContext(&s) == got, "digest hit rebuilt context")
	require.NoError(t, s.LoadEntries(raw("side")))
	side := recordedContext(&s)
	require.Thatf(t, side != nil && len(side.Tools) == 1 && side.Tools[0].Name == "list" && side.Categories["assistant"] == 0 && got.Tools[0].Name == "find", "branch cache crossed leaves: %+v", side)
	if err := s.LoadEntries(raw("missing")); err == nil || recordedContext(&s) != side {
		t.Fatal("invalid branch replaced prior snapshot")
	}
	path := filepath.Join(t.TempDir(), "preview.jsonl")
	lines[4] = strings.Replace(lines[4], "List files", "New description", 1)
	file := `{"type":"session","id":"native"}` + "\n" + strings.Join(lines, "\n") + "\n"
	require.NoError(t, os.WriteFile(path, []byte(file), 0600))
	_, p, err = s.SnapshotPreparation().PrepareFile(path)
	require.NoError(t, err)
	s.ApplySnapshot(p)
	cold := recordedContext(&s)
	require.Thatf(t, cold != nil && len(cold.Tools) == 1 && cold.Tools[0].Description == "New description" && side.Tools[0].Description == "List files", "cold projection reused stale declaration: %+v", cold)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, string(data) == file, "preview changed session file")
	require.NoError(t, s.LoadEntries(raw("result")))
	require.That(t, maps.Equal(recordedContext(&s).Categories, want), "cold to hot reused wrong branch")
	require.NoError(t, s.LoadState(json.RawMessage(`{"sessionId":"different"}`)))
	require.That(t, recordedContext(&s) == nil, "estimate survived identity change")
}

func TestRecordedContextCheckpointPreview(t *testing.T) {
	const body = `{"type":"session","id":"saved"}
{"type":"message","id":"u","message":{"role":"user","content":"original text"}}
{"type":"compaction","id":"c","parentId":"u","firstKeptEntryId":"u","summary":"four","systemMessage":{"role":"system","sections":{"skills":"four"},"toolsAdded":[{"name":"read","description":"Open a file"}]}}
{"type":"context_edit","id":"e","parentId":"c","targetId":"u","replacement":{"content":"new"}}
{"type":"custom_message","id":"m","parentId":"e","content":"extension"}
`
	path := filepath.Join(t.TempDir(), "saved.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	var s State
	header, p, err := s.SnapshotPreparation().PrepareFile(path)
	require.NoError(t, err)
	s.ApplySnapshot(p)
	s.ID, s.File = header.ID, path
	got := recordedContext(&s)
	require.Thatf(t, got != nil && !(got.Partial) && got.Categories["skills"] == 1 && got.Categories["user"] == 1 && got.Categories["compacted"] == 1 && got.Categories["extensions"] == 3 && len(got.Tools) == 1, "cold checkpoint: %+v", got)
	require.That(t, s.Items[0].Text == "original text", "edit changed displayed history")
	for _, e := range s.entriesCache.path {
		require.That(t, e.contextBytes() == len(e.ID)+len(e.Type)+len(e.Summary), "raw context fields retained")
	}
	_, lines, _ := strings.Cut(strings.TrimSpace(body), "\n")
	raw := json.RawMessage(`{"entries":[` + strings.ReplaceAll(lines, "\n", ",") + `]}`)
	require.NoError(t, s.LoadEntries(raw))
	require.That(t, reflect.DeepEqual(recordedContext(&s), got) && s.Items[0].Text == "original text")
	key := driver.NativeKey{Kind: "pi", ID: header.ID}
	for _, prep := range []shared.SnapshotPreparation{shared.TimelinePreparation(), shared.WholeRoutePreparation(key, nil)} {
		rows, err := (SnapshotPreparation{Request: prep}).PrepareSpans(t.Context(), header, path, strings.NewReader(lines), []driver.Span{{}}, SpanOptions{Rich: true})
		require.NoError(t, err)
		require.That(t, rows[0].Err == nil && rows[0].Items[0].Text == "original text")
		if prep.WholeRoute() == nil {
			require.That(t, rows[0].RouteContext == nil)
		} else {
			require.That(t, reflect.DeepEqual(rows[0].RouteContext.RecordedContext(key, "m"), got))
		}
	}
	_, history, err := readPreviewHistory(path)
	require.NoError(t, err)
	idx, err := entryIndex(history.entries)
	require.NoError(t, err)
	for _, after := range []string{"", "u"} {
		tree, err := s.snapshotFromIndex(history.entries, history.leaf, idx, map[string]cachedMessage{}, after, true, false, false)
		require.NoError(t, err)
		require.That(t, tree.context == nil, "span exposed a context overlay")
	}
}

func TestRecordedContextWholeRouteSpan(t *testing.T) {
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
	const user = `{"type":"message","id":"u","message":{"role":"user","content":"keep"}}`
	const system = `,{"type":"message","id":"s","parentId":"u","message":{"role":"system","toolsAdded":[{"name":"old","description":"Stale"}]}}`
	var s State
	check := func(entries string) {
		t.Helper()
		raw := json.RawMessage(`{"entries":[` + entries + `]}`)
		require.NoError(t, s.LoadEntries(raw))
		p, err := s.SnapshotPreparation().Prepare(nil, raw, nil)
		require.NoError(t, err)
		require.That(t, p.hasEntries && !p.state.entriesCache.gap, "replay failure is not a history gap")
		require.That(t, recordedContext(&s) == nil && s.Items[0].Text == "keep", "fallback hid history or exposed obsolete declarations")
		key := driver.NativeKey{Kind: "pi", ID: "n"}
		body := strings.ReplaceAll(entries, `,{"type":`, "\n"+`{"type":`)
		rows, err := (SnapshotPreparation{Request: shared.WholeRoutePreparation(key, nil)}).PrepareSpans(t.Context(), Header{Type: "session", ID: key.ID}, "", strings.NewReader(body), []driver.Span{{}}, SpanOptions{Rich: true})
		require.NoError(t, err)
		row := rows[0]
		require.That(t, row.Err == nil && row.Items[0].Text == "keep")
		require.That(t, row.RouteContext.RecordedContext(key, row.History.Through) == nil)
		require.That(t, (row.RouteContext != nil) == (entries == user), "only the undeclared prefix may continue")
	}
	check(user)
	check(user + system + `,{"type":"message","id":"bad","parentId":"s","message":{"role":"system","toolsRemoved":[{"name":1}]}}`)
	check(user + system + `,{"type":"compaction","id":"bad","parentId":"s","firstKeptEntryId":false,"systemMessage":[1],"content":false,"replacement":123}`)
	check(user + system + `,{"type":"context_edit","id":"big","parentId":"s","targetId":"u","replacement":{"content":"` + strings.Repeat("x", 8<<20) + `"}}`)
	var entries strings.Builder
	entries.WriteString(user + system)
	parent := "s"
	for i := range 8191 {
		fmt.Fprintf(&entries, `,{"type":"label","id":"%d","parentId":"%s"}`, i, parent)
		parent = fmt.Sprint(i)
	}
	check(entries.String())
}
