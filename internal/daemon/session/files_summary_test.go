package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func summaryFixture(cwd, name, parent, first string) []byte {
	header, _ := json.Marshal(Header{Type: "session", ID: "source", Cwd: cwd, ParentSession: parent,
		Fork: &ForkProvenance{Version: 1, SourceID: "parent", UserEntryID: "u", CutoffEntryID: "a", Turn: 1}})
	user, _ := json.Marshal(map[string]any{"type": "message", "id": "u", "message": map[string]any{"role": "user", "content": first}})
	info, _ := json.Marshal(map[string]any{"type": "session_info", "id": "name", "name": name})
	return []byte(string(header) + "\n" + string(user) + "\n" + string(info) + "\n")
}

func writeSessionFixture(t testing.TB, root, name string, raw []byte) string {
	t.Helper()
	path := filepath.Join(root, "sessions", name+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, raw, 0600))
	return path
}

func onlySummary(t *testing.T, root string) Summary {
	t.Helper()
	got, err := List(root, "")
	require.Thatf(t, err == nil && len(got) == 1, "List: len=%d err=%v", len(got), err)
	return got[0]
}

func TestListSummaryFastPathMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, record, want string
	}{
		{"plain rename", `{"type":"session_info","name":"latest"}`, "latest"},
		{"escaped type", `{"type":"session_\u0069nfo","name":"escaped"}`, "escaped"},
		{"escaped key", `{"\u0074ype":"session_info","name":"escaped key"}`, "escaped key"},
		{"empty name", `{"type":"session_info","name":""}`, ""},
		{"message mentioning type", `{"type":"message","name":"wrong","message":{"role":"assistant","content":"session_info"}}`, "Original"},
		{"ordinary payload", `{"type":"message","name":"wrong","message":{"role":"toolResult","content":"large output"}}`, "Original"},
		{"duplicate type", `{"type":"message","type":"session_\u0069nfo","name":"last type"}`, "last type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			raw := append(summaryFixture(t.TempDir(), "Original", "/parent", "first"), []byte(tc.record+"\n")...)
			writeSessionFixture(t, root, "cwd/session", raw)
			if got := onlySummary(t, root); got.Name != tc.want || got.FirstMessage != "first" {
				t.Fatalf("summary = %+v, want name %q", got, tc.want)
			}
		})
	}
}

// A valid record beyond the background scan budget but below the strict
// history limit. Pad with whitespace so decoded metadata stays small.
func oversizedRecordFixture(t *testing.T, root, name string, before, after []string) string {
	t.Helper()
	header := `{"type":"session","version":3,"id":"big","cwd":"/big"}` + "\n" + strings.Join(before, "\n") + "\n"
	path := writeSessionFixture(t, root, name, []byte(header))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	defer f.Close()
	padding := strings.Repeat(" ", 64<<10)
	for range (64 << 20) / len(padding) {
		_, err = f.WriteString(padding)
		require.NoError(t, err)
	}
	_, err = f.WriteString(`{"type":"custom","id":"large"}` + "\n" + strings.Join(after, "\n") + "\n")
	require.NoError(t, err)
	return path
}

func TestScansIsolateOversizedRecordToItsFile(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 4, 18, 13, 0, 0, 0, time.UTC)
	stamp := now.Format(time.RFC3339)
	writeSessionFixture(t, root, "healthy/one", []byte(`{"type":"session","id":"healthy","cwd":"/healthy"}`+"\n"+activityEntry("h1", stamp, "user", "healthy prompt")+"\n"))
	big := oversizedRecordFixture(t, root, "big/one",
		[]string{activityEntry("b1", stamp, "user", "before the record")},
		[]string{`{"type":"session_info","id":"n","name":"named after"}`, activityEntry("b2", stamp, "user", "after the record")})

	list, cache, err := (SummaryCache{}).Refresh(root, "")
	require.Thatf(t, err == nil, "one oversized record failed the whole listing: %v", err)
	got := map[string]Summary{}
	for _, s := range list {
		got[s.ID] = s
	}
	require.Thatf(t, len(list) == 2 && got["healthy"].FirstMessage == "healthy prompt", "healthy session missing: %+v", list)
	// The affected session stays selectable and its later records are read.
	if s := got["big"]; s.Path != big || s.FirstMessage != "before the record" || s.Name != "named after" {
		t.Fatalf("oversized session summary: %+v", s)
	}
	if again, _, err := cache.Refresh(root, ""); err != nil || len(again) != 2 {
		t.Fatalf("cached listing: len=%d err=%v", len(again), err)
	}

	window, _, err := (ActivityCache{}).Refresh(context.Background(), root, now)
	require.Thatf(t, err == nil, "one oversized record failed the whole activity scan: %v", err)
	if window.Counts[window.TodayIndex] != 3 || window.Stats.TodaySessions != 2 {
		t.Fatalf("activity around the oversized record: turns=%d stats=%+v", window.Counts[window.TodayIndex], window.Stats)
	}

	// The same file must be readable in full when selected.
	raw, err := ReadFile(big)
	require.NoError(t, err)
	if !strings.Contains(string(raw), `"id":"large"`) {
		t.Fatal("large record missing from history")
	}
	_, err = InspectMutationFile(big, "big")
	require.NoError(t, err)
	var state State
	_, _, err = state.SnapshotPreparation().PrepareFile(big)
	require.NoError(t, err)
	_, err = UnfinishedFile(big)
	require.NoError(t, err)
}

func TestScansSkipFileWithOversizedHeader(t *testing.T) {
	root := t.TempDir()
	writeSessionFixture(t, root, "healthy/one", []byte(`{"type":"session","id":"healthy","cwd":"/healthy"}`+"\n"))
	path := writeSessionFixture(t, root, "broken/one", nil)
	require.NoError(t, os.Truncate(path, 64*1024*1024+1))
	if got := onlySummary(t, root); got.ID != "healthy" {
		t.Fatalf("listing: %+v", got)
	}
	if _, _, err := (ActivityCache{}).Refresh(context.Background(), root, time.Now()); err != nil {
		t.Fatalf("activity scan: %v", err)
	}
}
