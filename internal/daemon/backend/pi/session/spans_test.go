package session

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

var historyLines = []string{
	`{"type":"message","id":"before","message":{"role":"user","content":"repeat","timestamp":1}}`,
	`{"type":"model_change","id":"cut","parentId":"before"}`,
	`{"type":"message","id":"image","parentId":"cut","message":{"role":"user","content":[{"type":"text","text":"see"},{"type":"image","mimeType":"image/png","data":"fixture-image"}]}}`,
	`{"type":"message","id":"answer","parentId":"image","message":{"role":"assistant","content":[{"type":"thinking","thinking":"fixture-reasoning"},{"type":"text","text":"answer-text"},{"type":"toolCall","name":"read","id":"call-1","arguments":{"path":"example"}}]}}`,
	`{"type":"message","id":"result","parentId":"answer","message":{"role":"toolResult","toolName":"read","toolCallId":"call-1","content":"tool-output","details":{"ok":true}}}`,
	`{"type":"compaction","id":"compact","parentId":"result","summary":"fixture summary"}`,
	`{"type":"message","id":"repeat","parentId":"compact","message":{"role":"user","content":"repeat","timestamp":1}}`,
	`{"type":"message","id":"sibling","parentId":"before","message":{"role":"user","content":"wrong branch"}}`,
}

func TestNestedMessageSpans(t *testing.T) {
	const body = `{"type":"message","id":"top","message":{"role":"toolResult","toolCallId":"read","toolName":"read","content":"public"}}
{"type":"message","id":"child","parentId":"top","message":{"role":"toolResult","parentToolCallId":"parent","toolCallId":"read","toolName":"read","content":"private"}}
{"type":"message","id":"nested","parentId":"child","parentToolCallId":"parent","message":{"role":"assistant","content":"private"}}
{"type":"message","id":"tail","parentId":"nested","message":{"role":"assistant","content":"done"}}`
	header := Header{Type: "session", ID: "fixture", Cwd: "/fixture"}
	spans := []driver.Span{{}, {After: "top", Through: "nested"}}
	rows, err := (SnapshotPreparation{}).PrepareSpans(t.Context(), header, "", strings.NewReader(body), spans, SpanOptions{Rich: true})
	require.NoError(t, err)
	full, hidden := rows[0], rows[1]
	require.That(t, full.MessageCount == 4 && slices.Equal(full.ItemEntries, []string{"top", "tail"}) &&
		full.Items[0].Text == "public" && full.Items[1].MessageIndex == 4, full)
	require.That(t, len(full.History.Records) == 1 && full.History.Records[0].Parent == "nested", full.History)
	require.That(t, hidden.MessageCount == 2 && len(hidden.Items) == 0 && len(hidden.History.Records) == 0 &&
		hidden.History.Through == "nested" && hidden.History.Fingerprint != "", hidden)
}

func TestUserEchoBranch(t *testing.T) {
	const body = `{"type":"message","id":"a","message":{"role":"user","content":"input","timestamp":1}}
{"type":"message","id":"b","parentId":"a","message":{"role":"user","content":"private","timestamp":2}}
{"type":"message","id":"c","parentId":"a","message":{"role":"user","content":"public","timestamp":2}}`
	spans := []driver.Span{{After: "a"}, {After: "a", Through: "b"}}
	rows, err := (SnapshotPreparation{}).PrepareSpans(t.Context(), Header{Type: "session", ID: "s"}, "", strings.NewReader(body), spans, SpanOptions{Rich: true})
	require.NoError(t, err)
	require.That(t, len(rows[0].UserEchoes) == 0 && rows[1].UserEchoes["b/0"] == "2", rows)
}

func TestMultiBackendPiProjectionSpans(t *testing.T) {
	header := Header{Type: "session", ID: "fixture", Cwd: "/fixture"}
	seen := map[string]int{}
	spans := []driver.Span{{Through: "cut"}, {After: "cut", Through: "compact"}, {After: "compact", Through: "repeat"}}
	body := strings.Join(historyLines, "\n")
	rows, err := (SnapshotPreparation{}).PrepareSpans(t.Context(), header, "", strings.NewReader(body), spans, SpanOptions{Rich: true, Verify: func(id string, _ []byte) error { seen[id]++; return nil }})
	require.That(t, err == nil && len(rows) == 3, err)
	require.That(t, len(seen) == len(historyLines), seen)
	for _, n := range seen {
		require.That(t, n == 1, "scanned twice", seen)
	}
	require.That(t, rows[0].Items[0].ID == "before/0" && rows[2].Items[0].ID == "repeat/0" && rows[2].Items[0].Text == "repeat", "dedup used text or wrong entry IDs")
	r := rows[1]
	require.Thatf(t, slices.Equal(r.ItemEntries, []string{"image", "answer", "answer", "result", "compact"}) && r.MessageCount == 4, "owners=%v count=%d", r.ItemEntries, r.MessageCount)
	require.That(t, r.Items[0].Images[0].Data == "fixture-image" && r.Items[1].Thinking == "fixture-reasoning" && r.Items[2].Text == "answer-text" && r.Items[3].Text == "tool-output" && r.Items[3].ToolID == "call-1" && string(r.Items[3].Arguments) == `{"path":"example"}` && string(r.Items[3].Details) == `{"ok":true}` && strings.Contains(r.Items[4].Text, "fixture summary"), "rich display lost data")
	require.That(t, len(r.History.Records) == 2 && r.History.Records[0].Text == "see" && r.History.Records[1].Text == "answer-text", "handoff received display-only content", r.History.Records)
}

func prepareTestFileSpans(t *testing.T, p SnapshotPreparation, path string, spans []driver.Span) (Header, []shared.ProjectedSpan, error) {
	t.Helper()
	h, f, r, info, err := openPreview(path)
	if err != nil {
		return Header{}, nil, err
	}
	defer f.Close()
	rows, err := p.PrepareSpans(t.Context(), h, path, r, spans, SpanOptions{Rich: true})
	if err != nil {
		return h, nil, err
	}
	if err := checkSessionFileVersion(path, info); err != nil {
		return h, nil, err
	}
	return h, rows, nil
}

func TestMultiBackendPiBoundedFileIntegrity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	const hdr = `{"type":"session","id":"fixture","cwd":"/fixture"}`
	body := strings.Join(historyLines, "\n")
	save := func(s string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(s), 0600))
	}
	save(hdr + "\n" + body)
	p := SnapshotPreparation{}
	sp := driver.Span{After: "cut", Through: "compact"}
	_, rows, err := prepareTestFileSpans(t, p, path, []driver.Span{sp})
	require.NoError(t, err)
	sp.Fingerprint = rows[0].History.Fingerprint
	for _, tc := range []struct {
		name, header, body string
		valid              bool
	}{
		{"sibling edit", hdr, strings.Replace(body, "wrong branch", "new sibling", 1), true},
		{"changed ancestor", hdr, strings.Replace(body, "repeat", "rewritten", 1), false},
		{"changed invisible block", hdr, strings.Replace(body, "fixture-reasoning", "rewritten", 1), false},
		{"changed cwd", strings.Replace(hdr, "/fixture", "/other", 1), body, false},
		{"missing parent", hdr, strings.Replace(body, `"parentId":"answer"`, `"parentId":"gone"`, 1), false},
		{"cycle", hdr, strings.Replace(body, `"parentId":"answer"`, `"parentId":"compact"`, 1), false},
		{"duplicate off branch", hdr, body + "\n" + historyLines[7], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			save(tc.header + "\n" + tc.body)
			_, rows, err := prepareTestFileSpans(t, p, path, []driver.Span{sp})
			if tc.valid {
				require.That(t, err == nil && len(rows) == 1 && rows[0].History.Through == "compact", rows, err)
			} else if rows != nil || !errors.Is(err, driver.ErrHistory) {
				t.Fatal("did not fail closed", err)
			}
		})
	}
}

func TestPiColdDisplaySettings(t *testing.T) {
	body := `{"type":"model_change","id":"a","modelId":"native-model","provider":"original"}
{"type":"model_change","id":"sibling","parentId":"a","modelId":"other-model","provider":"wrong"}
{"type":"thinking_level_change","id":"b","parentId":"a","thinkingLevel":"high"}
{"type":"session_info","id":"name","parentId":"b","name":"Imported Pi"}`
	rows, err := (SnapshotPreparation{Request: shared.TimelinePreparation()}).PrepareSpans(t.Context(), Header{Type: "session", ID: "s", Cwd: "/fixture"}, "", strings.NewReader(body), []driver.Span{{}, {Through: "a"}}, SpanOptions{Rich: true})
	require.That(t, err == nil && len(rows) == 2, rows, err)
	p := rows[0]
	require.That(t, p.Model.ID == "native-model" && p.Model.Provider == "original" && p.Thinking == "high" && p.Name == "Imported Pi", p)
	require.That(t, rows[1].Thinking == "" && rows[1].Name == "", "sealed range inherited later settings")
}

func TestPiNativeSettingsHistory(t *testing.T) {
	header := Header{Type: "session", ID: "pi", Cwd: "/fixture"}
	project := func(lines ...string) driver.History {
		t.Helper()
		rows, err := (SnapshotPreparation{}).PrepareSpans(t.Context(), header, "", strings.NewReader(strings.Join(lines, "\n")), []driver.Span{{}}, SpanOptions{Verify: func(string, []byte) error { return nil }})
		require.NoError(t, err)
		return rows[0].History
	}
	const model = `{"type":"model_change","id":"model","provider":"fixture","modelId":"new"}`
	const level = `{"type":"thinking_level_change","id":"level","parentId":"model","thinkingLevel":"high"}`
	const user = `{"type":"message","id":"u","parentId":"level","message":{"role":"user","content":"first"}}`
	check := func(first string) {
		t.Helper()
		settings := project(first, level)
		h := project(first, level, user)
		require.That(t, settings.Through == "level" && len(settings.Records) == 0 && settings.Fingerprint != RootFingerprint(header), "missing native settings history")
		require.That(t, len(h.Records) == 1 && h.Records[0].Role == "user" && h.Records[0].Parent == "level", "lost native parent")
	}
	check(model)
	for _, patch := range []string{
		`"sections":{"identity":"Fixture agent"}`,
		`"toolsAdded":[{"name":"read","parameters":{"type":"object"}}]`,
		`"toolsRemoved":[{"name":"read"}]`,
	} {
		system := `{"type":"message","id":"model","message":{"role":"system","content":"","timestamp":1,` + patch + `}}`
		check(system)
	}
}
