package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/activity"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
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

// readEntriesFile returns the get_entries-compatible view of a saved file.
func readEntriesFile(path string) (json.RawMessage, error) {
	_, raw, err := readPreview(path, "", nil)
	return raw, err
}

func readSummaryFile(t *testing.T, path, cwd string) Summary {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	st, err := f.Stat()
	require.NoError(t, err)
	got, err := ReadFileSummary(f, path, cwd, st)
	require.NoError(t, err)
	return got
}

func TestListSummaryFastPathMetadata(t *testing.T) {
	t.Parallel()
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
			path := writeSessionFixture(t, root, "cwd/session", raw)
			got := readSummaryFile(t, path, "")
			require.Thatf(t, got.Name == tc.want && got.FirstMessage == "first", "summary = %+v, want name %q", got, tc.want)
		})
	}
}

// Pad a valid record to one byte past the scan budget (1 MiB by default so
// every reader still crosses multiple 64 KiB buffers; full 64 MiB under MOGU_STRESS=1).
// The strict history reader must still be able to decode it.
func oversizedRecordFixture(t *testing.T, root, name, prefix, record string, after ...string) string {
	t.Helper()
	limit := scanRecordLimit
	if os.Getenv("MOGU_STRESS") != "1" {
		limit = 1 << 20
		oldScan, oldActivity := scanRecordLimit, activity.MaxRecordBytes
		scanRecordLimit, activity.MaxRecordBytes = limit, limit
		t.Cleanup(func() {
			scanRecordLimit, activity.MaxRecordBytes = oldScan, oldActivity
		})
	}
	path := writeSessionFixture(t, root, name, []byte(prefix))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	defer f.Close()
	padding := strings.Repeat(" ", 64<<10)
	for n := limit + 1 - len(record); n > 0; n -= len(padding) {
		_, err = f.WriteString(padding[:min(n, len(padding))])
		require.NoError(t, err)
	}
	_, err = f.WriteString(record + "\n" + strings.Join(after, "\n") + "\n")
	require.NoError(t, err)
	return path
}

func activityEntry(id, stamp, role, body string) string {
	return fmt.Sprintf(`{"type":"message","id":%q,"timestamp":%q,"message":{"role":%q,"content":%q}}`, id, stamp, role, body)
}

func CheckScansIsolateOversizedRecordToItsFile(t *testing.T, source func(string) shared.ActivitySource) {
	root := t.TempDir()
	now := time.Date(2026, 4, 18, 13, 0, 0, 0, time.UTC)
	stamp := now.Format(time.RFC3339)
	healthy := writeSessionFixture(t, root, "healthy/one", []byte(`{"type":"session","id":"healthy","cwd":"/healthy"}`+"\n"+activityEntry("h1", stamp, "user", "healthy prompt")+"\n"))
	big := oversizedRecordFixture(t, root, "big/one",
		`{"type":"session","version":3,"id":"big","cwd":"/big"}`+"\n"+activityEntry("b1", stamp, "user", "before the record")+"\n",
		`{"type":"custom","id":"large"}`,
		`{"type":"session_info","id":"n","name":"named after"}`, activityEntry("b2", stamp, "user", "after the record"))

	h := readSummaryFile(t, healthy, "")
	require.Thatf(t, h.ID == "healthy" && h.FirstMessage == "healthy prompt", "healthy session missing: %+v", h)
	// The affected session stays selectable and its later records are read.
	if s := readSummaryFile(t, big, ""); s.Path != big || s.FirstMessage != "before the record" || s.Name != "named after" {
		t.Fatalf("oversized session summary: %+v", s)
	}

	window, _, err := (shared.ActivityCache{}).Refresh(context.Background(), source(root), now)
	require.Thatf(t, err == nil, "one oversized record failed the whole activity scan: %v", err)
	require.Thatf(t, window.Counts[window.TodayIndex] == 3 && window.Stats.TodaySessions == 2, "activity around the oversized record: turns=%d stats=%+v", window.Counts[window.TodayIndex], window.Stats)

	// The same file must be readable in full when selected.
	raw, err := readEntriesFile(big)
	require.NoError(t, err)
	require.That(t, strings.Contains(string(raw), `"id":"large"`), "large record missing from history")
	_, err = InspectMutationFile(big, "big")
	require.NoError(t, err)
	_, _, err = PreviewFileMetadata(big)
	require.NoError(t, err)
	_, _, err = branchFileEvidence(big)
	require.NoError(t, err)
}

func CheckScansSkipFileWithOversizedHeader(t *testing.T, source func(string) shared.ActivitySource) {
	root := t.TempDir()
	now := time.Date(2026, 4, 18, 13, 0, 0, 0, time.UTC)
	stamp := now.Format(time.RFC3339)
	healthy := writeSessionFixture(t, root, "healthy/one", []byte(`{"type":"session","id":"healthy","cwd":"/healthy"}`+"\n"+activityEntry("h1", stamp, "user", "healthy")+"\n"))
	big := oversizedRecordFixture(t, root, "big/one", "", `{"type":"session","id":"big","cwd":"/big"}`,
		activityEntry("b1", stamp, "user", "must not count"))
	require.That(t, readSummaryFile(t, healthy, "").ID == "healthy")
	require.That(t, readSummaryFile(t, big, "") == (Summary{}), "oversized header summary should be empty")
	window, _, err := (shared.ActivityCache{}).Refresh(context.Background(), source(root), now)
	require.NoError(t, err)
	require.Thatf(t, window.Counts[window.TodayIndex] == 1 && window.Stats.TodaySessions == 1, "activity: turns=%d sessions=%d", window.Counts[window.TodayIndex], window.Stats.TodaySessions)
}

func TestListSummarySkipsNestedFirstMessage(t *testing.T) {
	t.Parallel()
	root, cwd := t.TempDir(), t.TempDir()
	lines := strings.Join([]string{
		fmt.Sprintf(`{"type":"session","id":"nested","cwd":%q}`, cwd),
		`{"type":"message","id":"c1","parentToolCallId":"tool-1","message":{"role":"user","content":"subagent env prompt"}}`,
		`{"type":"message","id":"c2","message":{"role":"user","parentToolCallId":"tool-1","content":"subagent msg prompt"}}`,
		`{"type":"message","id":"u1","message":{"role":"user","content":"top level prompt"}}`,
		`{"type":"message","id":"big","message":{"role":"toolResult","content":"contains \"session\" and \u001b[31m ansi"}}`,
		`{"type":"session_info","id":"n1","name":"Renamed"}`,
	}, "\n") + "\n"
	path := writeSessionFixture(t, root, "proj/nested", []byte(lines))
	got := readSummaryFile(t, path, "")
	require.Thatf(t, got.FirstMessage == "top level prompt" && got.Name == "Renamed", "summary = %+v", got)
}
