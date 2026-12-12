package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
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

func TestMultiBackendPiProjectionSpans(t *testing.T) {
	var state State
	state.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"repeat","timestamp":1}}`))
	alias := state.live[0].id
	if err := state.LoadEntries(json.RawMessage(`{"entries":[` + strings.Join(historyLines, ",") + `],"leafId":"repeat"}`)); err != nil {
		t.Fatal(err)
	}
	if state.Leaf() != "repeat" {
		t.Fatal(state.Leaf())
	}
	header := Header{Type: "session", ID: "fixture", Cwd: "/fixture"}
	seen := map[string]int{}
	spans := []driver.Span{{Through: "cut"}, {After: "cut", Through: "compact"}, {After: "compact", Through: "repeat"}}
	body := strings.Join(historyLines, "\n")
	rows, err := state.SnapshotPreparation().PrepareSpans(t.Context(), header, "", strings.NewReader(body), spans, SpanOptions{Rich: true, Verify: func(id string, _ []byte) error { seen[id]++; return nil }})
	if err != nil || len(rows) != 3 {
		t.Fatal(err)
	}
	if len(seen) != len(historyLines) {
		t.Fatal(seen)
	}
	for _, n := range seen {
		if n != 1 {
			t.Fatal("scanned twice", seen)
		}
	}
	if rows[0].Items[0].ID != alias+"/0" || rows[2].Items[0].ID == alias+"/0" || rows[2].Items[0].Text != "repeat" {
		t.Fatal("dedup used text or lost fork alias")
	}
	r := rows[1]
	if !slices.Equal(r.ItemEntries, []string{"image", "answer", "answer", "result", "compact"}) || r.MessageCount != 4 {
		t.Fatalf("owners=%v count=%d", r.ItemEntries, r.MessageCount)
	}
	if r.Items[0].Images[0].Data != "fixture-image" || r.Items[1].Thinking != "fixture-reasoning" || r.Items[2].Text != "answer-text" || r.Items[3].Text != "tool-output" || r.Items[3].ToolID != "call-1" || string(r.Items[3].Arguments) != `{"path":"example"}` || string(r.Items[3].Details) != `{"ok":true}` || !strings.Contains(r.Items[4].Text, "fixture summary") {
		t.Fatal("rich display lost data")
	}
	if len(r.History.Records) != 2 || r.History.Records[0].Text != "see" || r.History.Records[1].Text != "answer-text" {
		t.Fatal("handoff received display-only content", r.History.Records)
	}
	// A live suffix remains attributable after the record becomes persistent.
	state.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":"stream"}}`))
	items, count, err := state.ItemsAfter("compact")
	if err != nil || len(items) != 2 || count != 2 || items[0].Text != "repeat" || items[1].Text != "stream" {
		t.Fatal(items, count, err)
	}
	if _, _, err := state.ItemsAfter(alias); !errors.Is(err, driver.ErrHistory) {
		t.Fatal("display alias used as boundary", err)
	}
	if _, _, err := state.ItemsAfter("sibling"); !errors.Is(err, driver.ErrHistory) {
		t.Fatal("sibling boundary", err)
	}
}

func TestMultiBackendPiBoundedFileIntegrity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	const hdr = `{"type":"session","id":"fixture","cwd":"/fixture"}`
	body := strings.Join(historyLines, "\n")
	save := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(hdr + "\n" + body)
	p := SnapshotPreparation{}
	sp := driver.Span{After: "cut", Through: "compact"}
	_, rows, err := p.PrepareFileSpans(t.Context(), path, []driver.Span{sp})
	if err != nil {
		t.Fatal(err)
	}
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
			_, rows, err := p.PrepareFileSpans(t.Context(), path, []driver.Span{sp})
			if tc.valid {
				if err != nil || len(rows) != 1 || rows[0].History.Through != "compact" {
					t.Fatal(rows, err)
				}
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
	rows, err := TimelinePreparation().PrepareSpans(t.Context(), Header{Type: "session", ID: "s", Cwd: "/fixture"}, "", strings.NewReader(body), []driver.Span{{}, {Through: "a"}}, SpanOptions{Rich: true})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if p := rows[0]; p.Model.ID != "native-model" || p.Model.Provider != "original" || p.Thinking != "high" || p.Name != "Imported Pi" {
		t.Fatal(p)
	}
	if rows[1].Thinking != "" || rows[1].Name != "" {
		t.Fatal("sealed range inherited later settings")
	}
}

func TestHandoffSettingsRequireUnbrokenPath(t *testing.T) {
	header := Header{Type: "session", ID: "pi", Cwd: "/fixture"}
	root := RootFingerprint(header)
	project := func(lines ...string) driver.History {
		t.Helper()
		rows, err := (SnapshotPreparation{}).PrepareSpans(t.Context(), header, "", strings.NewReader(strings.Join(lines, "\n")), []driver.Span{{}}, SpanOptions{Verify: func(string, []byte) error { return nil }})
		if err != nil {
			t.Fatal(err)
		}
		return rows[0].History
	}
	const model = `{"type":"model_change","id":"model","provider":"fixture","modelId":"new"}`
	const level = `{"type":"thinking_level_change","id":"level","parentId":"model","thinkingLevel":"high"}`
	const user = `{"type":"message","id":"u","parentId":"level","message":{"role":"user","content":"first"}}`
	if !project(model, level).AtStart("", root) || !project(model, level, user).FirstUserAt("", root) {
		t.Fatal("valid settings prefix was lost")
	}
	for _, patch := range []string{
		`"sections":{"identity":"Fixture agent"}`,
		`"toolsAdded":[{"name":"read","parameters":{"type":"object"}}]`,
		`"toolsRemoved":[{"name":"read"}]`,
	} {
		system := `{"type":"message","id":"model","message":{"role":"system","content":"","timestamp":1,` + patch + `}}`
		h := project(system, level, user)
		if !project(system, level).AtStart("", root) || !h.FirstUserAt("", root) || h.FirstUserAt("", "wrong") || h.Records[0].Parent != "level" {
			t.Fatal("invalid system settings boundary", patch)
		}
	}
	for _, other := range []string{
		`{"type":"message","id":"model","message":{"role":"system","content":""}}`,
		`{"type":"message","id":"model","message":{"role":"system","sections":{"identity":"x"}}}`,
		`{"type":"message","id":"model","message":{"role":"system","content":null,"sections":{"identity":"x"}}}`,
		`{"type":"message","id":"model","message":{"role":"system","content":"hidden","sections":{"identity":"x"}}}`,
		`{"type":"message","id":"model","message":{"role":"system","content":[{"type":"toolCall"}],"sections":{"identity":"x"}}}`,
		`{"type":"message","id":"model","message":{"role":"system","content":"","sections":{}}}`,
		`{"type":"message","id":"model","message":{"role":"system","content":"","toolsAdded":[{}]}}`,
		`{"type":"message","id":"model","message":{"role":"system","content":"","toolsRemoved":true}}`,
		`{"type":"message","id":"model","message":{"role":"system","content":"","sections":{"identity":"x"},"customType":"other"}}`,
		`{"type":"message","id":"model","message":{"role":"system","content":"","sections":{"identity":"x"},"toolCallId":"call-1"}}`,
		`{"type":"message","id":"model","data":{},"message":{"role":"system","content":"","sections":{"identity":"x"}}}`,
		`{"type":"message","id":"model","message":{"role":"toolResult","content":"output"}}`,
		`{"type":"message","id":"model","message":{"role":"assistant","content":"existing"}}`,
		`{"type":"custom","id":"model","customType":"other"}`,
		`{"type":"compaction","id":"model","summary":"other"}`,
		`{"type":"model_change","id":"model","provider":"fixture"}`,
		`{"type":"model_change","id":"model","provider":"fixture","modelId":"new","message":{"role":"user","content":"hidden"}}`,
	} {
		if project(other, level).AtStart("", root) || project(other, level, user).FirstUserAt("", root) {
			t.Fatal("non-setting entry treated as transparent", other)
		}
	}
	if project(`{"type":"message","id":"sibling","message":{"role":"user","content":"other branch"}}`, model, level).AtStart("", root) {
		t.Fatal("accepted a branched target as fresh")
	}
}
