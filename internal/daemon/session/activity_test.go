package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func writeSessionFixture(t testing.TB, root, name string, raw []byte) string {
	t.Helper()
	path := filepath.Join(root, "sessions", name+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, raw, 0600))
	return path
}

func activityFixture(t *testing.T, root, project, file, parent string, entries ...string) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"type": "session", "cwd": "/" + project, "parentSession": parent})
	require.NoError(t, err)
	return writeSessionFixture(t, root, filepath.Join(project, file+".jsonl"), []byte(string(header)+"\n"+strings.Join(entries, "\n")+"\n"))
}

func activityEntry(id, stamp, role, body string) string {
	return fmt.Sprintf(`{"type":"message","id":%q,"timestamp":%q,"message":{"role":%q,"content":%q}}`, id, stamp, role, body)
}

func TestActivityAllProjectsAndInheritedPrompts(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 4, 18, 13, 0, 0, 0, time.UTC)
	stamp := "2026-04-18T01:00:00Z"
	user := activityEntry("user-1", stamp, "user", "original")
	legacy := activityEntry("", stamp, "user", "legacy")
	parent := activityFixture(t, root, "a", "origin", "", user, legacy,
		activityEntry("old", "2025-08-10T23:59:59Z", "user", "before window"),
		activityEntry("oldest", "2025-08-11T00:00:00Z", "user", "at first midnight"),
		activityEntry("assistant", stamp, "assistant", "not a prompt"),
		activityEntry("missing", "", "user", "undated"), "{broken")
	fork := activityFixture(t, root, "b", "fork", parent,
		activityEntry("user-1", "2026-04-18T03:00:00+02:00", "user", "original"),
		activityEntry("rewritten", stamp, "user", "legacy"),
		activityEntry("user-2", stamp, "user", "original"), // independent ID, same timestamp and text
		fmt.Sprintf(`{"type":"message","id":"numeric","message":{"role":"us\u0065r","timestamp":%d}}`, now.UnixMilli()))
	activityFixture(t, root, "c", "nested", fork, activityEntry("rewritten", stamp, "user", "legacy"))
	activityFixture(t, root, "d", "copy", "", user)
	writeSessionFixture(t, root, "not-session.jsonl", []byte(user+"\n"+user))
	window, _, err := (session.ActivityCache{}).Refresh(context.Background(), piSource(root), now)
	var want [session.ActivityDays]int
	want[0], want[session.ActivityDays-2] = 1, 4
	require.Thatf(t, err == nil && window.Counts == want && window.Start.Equal(time.Date(2025, 8, 11, 0, 0, 0, 0, time.UTC)), "unexpected window: %+v, %v", window, err)
}

func TestActivityStopsAtSecondSessionHeader(t *testing.T) {
	root, ledger := t.TempDir(), t.TempDir()
	now := time.Date(2026, 4, 18, 13, 0, 0, 0, time.UTC)
	stamp := now.Format(time.RFC3339)
	other := activityEntry("b", stamp, "user", "second")
	reply := dashboardAssistant("b-reply", now, "other", `{"input":9}`)
	path := activityFixture(t, root, "a", "first", "",
		activityEntry("a", stamp, "user", "first"), "{broken",
		dashboardAssistant("a-reply", now, "owner", `{"input":3}`),
		`{"type":"sess\u0069on","id":"B","cwd":"/b"}`, other, reply)
	var cache session.ActivityCache
	scan := func() *session.DashboardStats {
		t.Helper()
		w, next, err := cache.RefreshDashboard(t.Context(), piSource(root), ledger, now, nil)
		require.NoError(t, err)
		cache = next
		return w.Stats
	}
	for range 2 { // Cold scan and receipt replay.
		s := scan()
		require.Thatf(t, s.TodayTurns == 1 && s.TodayTools == 2 && s.Input == 3 && len(s.Models) == 1 && s.Models[0].Name == "owner", "crossed session boundary: %+v", s)
	}
	// Keep the first project's recorded work, and credit the second only
	// when it appears in its own file.
	require.NoError(t, os.Remove(path))
	activityFixture(t, root, "b", "second", "", other, reply)
	s := scan()
	require.Thatf(t, s.TodayTurns == 2 && s.TodayProjects == 2 && s.Input == 12, "wrong activity attribution: %+v", s)
}

func TestActivityRefreshAndRollingWindow(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 4, 19, 13, 0, 0, 0, time.UTC)
	file := activityFixture(t, root, "a", "session", "",
		activityEntry("expired", "2025-08-10T00:00:00Z", "user", "earlier"),
		activityEntry("oldest", "2025-08-11T00:00:00Z", "user", "initial first day"),
		activityEntry("today", "2026-04-19T00:00:00Z", "user", "today"))
	activityFixture(t, root, "b", "future", "", activityEntry("future", "2026-04-20T00:00:00Z", "user", "tomorrow"))
	ctx := context.Background()
	_, first, err := (session.ActivityCache{}).Refresh(ctx, piSource(root), now)
	require.Thatf(t, err == nil && len(first.ScannedFiles()[file].Prompts) == 2, "cache retained out-of-window records or failed: %v", err)
	window, second, err := first.Refresh(ctx, piSource(root), now)
	require.Thatf(t, err == nil && window.Counts[session.ActivityDays-1] == 1 && &first.ScannedFiles()[file].Prompts[0] == &second.ScannedFiles()[file].Prompts[0], "unchanged file was not reused: %+v, %v", window, err)
	window, rolled, err := second.Refresh(ctx, piSource(root), now.AddDate(0, 0, 1))
	require.Thatf(t, err == nil && window.Counts[0] == 0 && window.Counts[window.TodayIndex-1] == 1 && window.Counts[window.TodayIndex] == 1 && len(rolled.ScannedFiles()[file].Prompts) == 1, "incorrect rollover: %+v, %v", window, err)
	window, _, err = rolled.Refresh(ctx, piSource(root), now.AddDate(0, 0, -1))
	require.Thatf(t, err == nil && window.Counts[0] == 1 && window.Counts[1] == 0 && window.Counts[session.ActivityDays-1] == 0, "incorrect backward jump: %+v, %v", window, err)
	require.That(t, len(first.ScannedFiles()[file].Prompts) == 2, "refresh mutated old snapshot")
	file = activityFixture(t, root, "a", "session", "",
		activityEntry("updated", "2026-04-19T04:00:00Z", "user", "replacement"),
		activityEntry("new", "2026-04-19T23:00:00Z", "user", "another"))
	window, next, err := second.Refresh(ctx, piSource(root), now)
	require.Thatf(t, err == nil && window.Counts[0] == 0 && window.Counts[session.ActivityDays-1] == 2, "change not reflected: %+v, %v", window, err)
	backup := filepath.Join(root, "backup")
	require.NoError(t, os.Rename(file, backup))
	if err := os.Symlink(backup, file); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	window, _, err = next.Refresh(ctx, piSource(root), now)
	require.Thatf(t, err == nil && window.Counts[session.ActivityDays-1] == 0, "followed or cached a symlink replacement: %+v, %v", window, err)
}

func TestActivityLocalDaysAcrossDST(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("timezone data unavailable: %v", err)
	}
	root := t.TempDir()
	activityFixture(t, root, "a", "session", "",
		activityEntry("pre", "2026-03-08T04:59:59Z", "user", "March 7"),
		activityEntry("first", "2026-03-08T05:00:00Z", "user", "March 8 midnight"),
		activityEntry("after", "2026-03-09T03:59:59Z", "user", "March 8 before midnight"),
		activityEntry("next", "2026-03-09T04:00:00Z", "user", "March 9 midnight"))
	window, _, err := (session.ActivityCache{}).Refresh(context.Background(), piSource(root), time.Date(2026, 11, 8, 12, 0, 0, 0, zone))
	require.Thatf(t, err == nil && window.Counts[5] == 1 && window.Counts[6] == 2 && window.Counts[7] == 1 && window.Start == time.Date(2026, 3, 2, 0, 0, 0, 0, zone), "local DST boundary was not respected: %+v, %v", window, err)
}

func TestActivityCancellationAndIOError(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	_, cached, err := (session.ActivityCache{}).Refresh(context.Background(), piSource(root), now)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	window, returned, err := cached.Refresh(ctx, piSource(root), now.AddDate(0, 0, 1))
	require.Thatf(t, errors.Is(err, context.Canceled) && window == (session.ActivityWindow{}) && returned.StartDay() == cached.StartDay(), "cancel returned partial result: %+v, %v", window, err)
	if _, err := piSource(root).Read(context.Background(), "", io.MultiReader(strings.NewReader("{\"type\":\"session\"}\n"), activityErrorReader{}), session.ActivityRange{Zone: time.UTC, Today: 29}); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("record I/O error discarded: %v", err)
	}
}

type activityErrorReader struct{}

func (activityErrorReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
