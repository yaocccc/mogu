package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardStoreFloorsAndSharedProjects(t *testing.T) {
	now := time.Date(2026, 4, 18, 11, 0, 0, 0, time.UTC)
	store := func(floor int, usage string) DashboardSource {
		root := t.TempDir()
		raw := `{"type":"session","id":"same-session","cwd":"/shared"}` + "\n" +
			activityEntry("same-prompt", now.Format(time.RFC3339), "user", "prompt") + "\n" +
			dashboardAssistant("same-reply", now, "m", usage) + "\n"
		writeSessionFixture(t, root, "same-file", []byte(raw))
		seed := NewActivityWindow(now)
		seed.Counts[seed.TodayIndex] = floor
		return DashboardSource{AgentDir: root, Ledger: filepath.Join(t.TempDir(), "ledger"), Legacy: &seed}
	}
	a := store(4, `{"input":90,"cacheRead":10,"cacheWrite":0}`)
	b := store(7, `{"input":2,"cacheRead":8,"cacheWrite":0}`)
	read := func(sources ...DashboardSource) ActivityWindow {
		w, _, err := (ActivityCache{}).RefreshSources(t.Context(), sources, now, nil)
		require.NoError(t, err)
		return w
	}
	w := read(a, b)
	s := w.Stats
	if w.Counts[w.TodayIndex] != 11 || s.TodayTurns != 2 || s.TodaySessions != 2 || s.TodayProjects != 1 ||
		*s.TotalsForWeeks(1) != (ActivityTotals{Sessions: 2, Projects: 1}) || s.CacheHit == nil || *s.CacheHit != 18.0/110 {
		t.Fatalf("combined stores: heatmap=%d stats=%+v", w.Counts[w.TodayIndex], s)
	}
	a.Legacy, b.Legacy = nil, nil
	require.That(t, reflect.DeepEqual(w, read(b, a)), "reordering or replaying sources changed the window")
	require.That(t, read(a).Counts[w.TodayIndex] == 4, "second store bled into first ledger")

	// A single failed source must not publish a partial replacement.
	bad := DashboardSource{Ledger: t.TempDir(), CodexHome: func(context.Context) (string, error) { return "", os.ErrPermission }}
	_, _, err := (ActivityCache{}).RefreshSources(t.Context(), []DashboardSource{a, bad}, now, func(ActivityWindow) error {
		t.Fatal("published a partial snapshot")
		return nil
	})
	require.That(t, errors.Is(err, os.ErrPermission), "discarded failed identity check")
}

func TestDashboardRolloutReceipts(t *testing.T) {
	now := codexScanNow
	tomorrow := now.AddDate(0, 0, 1)
	root := t.TempDir()
	raw := codexLine(now, "session_meta", `{"id":"session","cwd":"/work"}`) +
		codexLine(now, "event_msg", `{"type":"user_message"}`) +
		codexLine(tomorrow, "event_msg", `{"type":"user_message"}`)
	path := writeSessionFixture(t, root, "a/rollout-one", []byte(raw))
	src := DashboardSource{Ledger: t.TempDir(), CodexHome: func(context.Context) (string, error) { return root, nil }}
	read := func(at time.Time, files int) ActivityWindow {
		w, cache, err := (ActivityCache{}).RefreshSources(t.Context(), []DashboardSource{src}, at, nil)
		require.NoError(t, err)
		require.Thatf(t, len(cache.files) == files && w.Stats.TodayTurns == 1, "%d files read, %+v", len(cache.files), w.Stats)
		return w
	}
	first := read(now, 1)
	require.That(t, reflect.DeepEqual(first, read(now, 0)), "cold replay changed Codex statistics")
	next := read(tomorrow, 1)
	require.That(t, next.Counts[next.TodayIndex-1] == 1, "replay dropped an earlier prompt")
	require.NoError(t, os.Remove(path))
	require.That(t, reflect.DeepEqual(next, read(tomorrow, 0)), "deletion lost recorded activity")
}

func TestDashboardRolloutCopiedTurn(t *testing.T) {
	now := time.Date(2026, 5, 12, 11, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		parentAt    time.Time
		incremental bool
	}{
		{"same-day", now.Add(-time.Minute), false},
		{"cross-day", now.Add(-24 * time.Hour), false},
		{"saved-parent", now.Add(-24 * time.Hour), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			src := DashboardSource{Ledger: t.TempDir(), CodexHome: func(context.Context) (string, error) { return root, nil }}
			read := func(files int) ActivityWindow {
				w, c, err := (ActivityCache{}).RefreshSources(t.Context(), []DashboardSource{src}, now, nil)
				require.NoError(t, err)
				require.Thatf(t, len(c.files) == files, "reparsed %d files, want %d", len(c.files), files)
				return w
			}
			// Older copies lack a child settings marker. The turn ID survives
			// even when the recorder rewrites every outer timestamp.
			common := func(at time.Time) string {
				return codexLine(at, "turn_context", `{"turn_id":"original","model":"m"}`) +
					codexLine(at, "event_msg", `{"type":"user_message"}`) +
					codexLine(at, "response_item", `{"type":"function_call"}`) +
					codexLine(at, "event_msg", `{"type":"token_count","info":{"last_token_usage":{"output_tokens":8}}}`)
			}
			writeSessionFixture(t, root, "rollout-z-parent", []byte(codexLine(tc.parentAt, "session_meta", `{"id":"parent"}`)+common(tc.parentAt)))
			files := 2
			if tc.incremental {
				read(1)
				files = 1
			}
			writeSessionFixture(t, root, "rollout-a-child", []byte(
				codexLine(now, "session_meta", `{"id":"child","forked_from_id":"parent"}`)+common(now)+
					codexLine(now, "turn_context", `{"turn_id":"branch","model":"m"}`)+
					codexLine(now, "event_msg", `{"type":"user_message"}`)+
					codexLine(now, "event_msg", `{"type":"token_count","info":{"last_token_usage":{"output_tokens":3}}}`)))
			w := read(files)
			tools := 0
			if activityDay(tc.parentAt) == activityDay(now) {
				tools = 1
			}
			s := w.Stats
			if w.Counts[w.TodayIndex-1] != 1-tools || w.Counts[w.TodayIndex] != 1+tools ||
				s.TodayTurns != 1+tools || s.TodayTools != tools || s.Output != 11 || !reflect.DeepEqual(s.Models, []ActivityCount{{"m", 2}}) {
				t.Fatalf("fork replayed parent work: %+v", s)
			}
			require.That(t, reflect.DeepEqual(w, read(0)), "receipt replay changed fork totals")
		})
	}
}

func TestDashboardRolloutWalkChecksIdentity(t *testing.T) {
	root := t.TempDir()
	home := func(context.Context) (string, error) { return root, nil }
	file := writeSessionFixture(t, root, "2026/04/18/rollout-a", nil)
	writeSessionFixture(t, root, "2026/04/18/not-rollout", nil)
	require.NoError(t, os.WriteFile(file+".bak", nil, 0600))
	require.NoError(t, os.Symlink(file, filepath.Join(root, "sessions", "rollout-link.jsonl")))
	require.NoError(t, os.Symlink(filepath.Dir(file), filepath.Join(root, "sessions", "link")))
	var seen []string
	err := walkRollouts(t.Context(), home, func(name string, _ *os.File, _ os.FileInfo) error {
		seen = append(seen, name)
		return nil
	})
	require.NoError(t, err)
	require.Thatf(t, reflect.DeepEqual(seen, []string{"2026/04/18/rollout-a.jsonl"}), "unexpected rollouts %v", seen)

	err = walkRollouts(t.Context(), home, func(_ string, _ *os.File, _ os.FileInfo) error {
		require.NoError(t, os.Rename(file, file+".old"))
		return os.WriteFile(file, nil, 0600)
	})
	require.That(t, err != nil, "accepted a rollout replaced mid-read")
}
