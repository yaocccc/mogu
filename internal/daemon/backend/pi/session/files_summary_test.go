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
			got := onlySummary(t, root)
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
	writeSessionFixture(t, root, "healthy/one", []byte(`{"type":"session","id":"healthy","cwd":"/healthy"}`+"\n"+activityEntry("h1", stamp, "user", "healthy prompt")+"\n"))
	big := oversizedRecordFixture(t, root, "big/one",
		`{"type":"session","version":3,"id":"big","cwd":"/big"}`+"\n"+activityEntry("b1", stamp, "user", "before the record")+"\n",
		`{"type":"custom","id":"large"}`,
		`{"type":"session_info","id":"n","name":"named after"}`, activityEntry("b2", stamp, "user", "after the record"))

	list, err := List(root, "")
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

	window, _, err := (shared.ActivityCache{}).Refresh(context.Background(), source(root), now)
	require.Thatf(t, err == nil, "one oversized record failed the whole activity scan: %v", err)
	require.Thatf(t, window.Counts[window.TodayIndex] == 3 && window.Stats.TodaySessions == 2, "activity around the oversized record: turns=%d stats=%+v", window.Counts[window.TodayIndex], window.Stats)

	// The same file must be readable in full when selected.
	raw, err := readEntriesFile(big)
	require.NoError(t, err)
	require.That(t, strings.Contains(string(raw), `"id":"large"`), "large record missing from history")
	_, err = InspectMutationFile(big, "big")
	require.NoError(t, err)
	var state State
	_, _, err = state.SnapshotPreparation().PrepareFile(big)
	require.NoError(t, err)
	_, _, err = branchFileEvidence(big)
	require.NoError(t, err)
}

func CheckScansSkipFileWithOversizedHeader(t *testing.T, source func(string) shared.ActivitySource) {
	root := t.TempDir()
	now := time.Date(2026, 4, 18, 13, 0, 0, 0, time.UTC)
	stamp := now.Format(time.RFC3339)
	writeSessionFixture(t, root, "healthy/one", []byte(`{"type":"session","id":"healthy","cwd":"/healthy"}`+"\n"+activityEntry("h1", stamp, "user", "healthy")+"\n"))
	oversizedRecordFixture(t, root, "big/one", "", `{"type":"session","id":"big","cwd":"/big"}`,
		activityEntry("b1", stamp, "user", "must not count"))
	got := onlySummary(t, root)
	require.Thatf(t, got.ID == "healthy", "listing: %+v", got)
	window, _, err := (shared.ActivityCache{}).Refresh(context.Background(), source(root), now)
	require.NoError(t, err)
	require.Thatf(t, window.Counts[window.TodayIndex] == 1 && window.Stats.TodaySessions == 1, "activity: turns=%d sessions=%d", window.Counts[window.TodayIndex], window.Stats.TodaySessions)
}

func TestListFollowsFileChanges(t *testing.T) {
	root, cwd, other := t.TempDir(), t.TempDir(), t.TempDir()
	raw := summaryFixture(cwd, "Original", "/parent", "first")
	path := writeSessionFixture(t, root, "cwd/session", raw)
	writeSessionFixture(t, root, "other/session", summaryFixture(other, "Other", "", "other"))
	refresh := func(dir string) []Summary {
		t.Helper()
		list, err := List(root, dir)
		require.NoError(t, err)
		return list
	}
	assert := func(dir, name, first string) {
		t.Helper()
		got := refresh(dir)
		require.Thatf(t, len(got) == 1 && got[0].Name == name && got[0].FirstMessage == first && got[0].Cwd == dir, "summary for %s: %+v, want name %q, first %q", dir, got, name, first)
	}
	write := func(path string, raw []byte, ts time.Time) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, raw, 0600))
		require.NoError(t, os.Chtimes(path, ts, ts))
	}
	stamp := time.Unix(1_700_000_000, 0)
	write(path, raw, stamp)
	assert(cwd, "Original", "first")

	// A growing log can be seen before all of its final record is persisted.
	appendRecord := func(text string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		require.NoError(t, err)
		_, err = f.WriteString(text)
		closeErr := f.Close()
		require.Thatf(t, err == nil && closeErr == nil, "append: %v, close: %v", err, closeErr)
		require.NoError(t, os.Chtimes(path, stamp, stamp))
	}
	appendRecord(`{"type":"session_info","name":"Updated`)
	assert(cwd, "Original", "first")
	appendRecord("\"}\n")
	assert(cwd, "Updated", "first") // Only the size has changed.
	write(path, raw, stamp)
	assert(cwd, "Original", "first") // Truncation drops the latest name.

	updated := summaryFixture(cwd, "New name", "/parent", "start")
	require.That(t, len(updated) == len(raw), "fixture must preserve size in the next two cases")
	stamp = stamp.Add(time.Second)
	write(path, updated, stamp)
	assert(cwd, "New name", "start") // Same inode and size, newer mtime.

	replacement := filepath.Join(root, "replacement")
	write(replacement, raw, stamp)
	require.NoError(t, os.Rename(replacement, path))
	assert(cwd, "Original", "first") // Same size and mtime, different inode.
	assert(other, "Other", "other")

	require.NoError(t, os.Rename(path, replacement))
	if got := refresh(cwd); len(got) != 0 {
		t.Fatalf("deleted log retained: %+v", got)
	}
}

func TestListMissingHistoryAndInvalidRoot(t *testing.T) {
	root := t.TempDir()
	got, err := List(root, "")
	require.NoError(t, err)
	require.Thatf(t, len(got) == 0, "missing history: %+v", got)

	file := filepath.Join(root, "agent-file")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	if _, err := List(file, ""); err == nil {
		t.Fatal("List accepted a regular file as the agent root")
	}
}

func TestListSkipsDirectorySymlinks(t *testing.T) {
	root, linkedRoot := t.TempDir(), t.TempDir()
	path := writeSessionFixture(t, root, "project/session", summaryFixture(t.TempDir(), "Original", "", "first"))
	sessions := filepath.Join(root, "sessions")
	if err := os.Symlink(filepath.Dir(path), filepath.Join(sessions, "alias")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	got := onlySummary(t, root)
	require.Thatf(t, got.Path == path, "unexpected session: %+v", got)

	require.NoError(t, os.Symlink(sessions, filepath.Join(linkedRoot, "sessions")))
	list, err := List(linkedRoot, "")
	require.NoError(t, err)
	require.Thatf(t, len(list) == 0, "followed symlinked sessions root: %+v", list)
}

func TestListDoesNotFollowReplacementSymlink(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	path := writeSessionFixture(t, root, "session", summaryFixture(cwd, "Original", "", "first"))
	target := filepath.Join(root, "renamed")
	require.NoError(t, os.Rename(path, target))
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if got, err := List(root, cwd); err != nil || len(got) != 0 {
		t.Fatalf("symlink retained or followed: %+v, %v", got, err)
	}
}

func TestListSummarySkipsNestedFirstMessage(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	lines := strings.Join([]string{
		fmt.Sprintf(`{"type":"session","id":"nested","cwd":%q}`, cwd),
		`{"type":"message","id":"c1","parentToolCallId":"tool-1","message":{"role":"user","content":"subagent env prompt"}}`,
		`{"type":"message","id":"c2","message":{"role":"user","parentToolCallId":"tool-1","content":"subagent msg prompt"}}`,
		`{"type":"message","id":"u1","message":{"role":"user","content":"top level prompt"}}`,
		`{"type":"message","id":"big","message":{"role":"toolResult","content":"contains \"session\" and \u001b[31m ansi"}}`,
		`{"type":"session_info","id":"n1","name":"Renamed"}`,
	}, "\n") + "\n"
	writeSessionFixture(t, root, "proj/nested", []byte(lines))
	got := onlySummary(t, root)
	require.Thatf(t, got.FirstMessage == "top level prompt" && got.Name == "Renamed", "summary = %+v", got)
}
