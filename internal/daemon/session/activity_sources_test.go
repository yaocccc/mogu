package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardStoreIsolationAndSharedProjects(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 18, 11, 0, 0, 0, time.UTC)
	store := func(usage string) session.DashboardSource {
		root := t.TempDir()
		raw := `{"type":"session","id":"same-session","cwd":"/shared"}` + "\n" +
			activityEntry("same-prompt", now.Format(time.RFC3339), "user", "prompt") + "\n" +
			dashboardAssistant("same-reply", now, "m", usage) + "\n"
		writeSessionFixture(t, root, "same-file", []byte(raw))
		return session.DashboardSource{Reader: piSource(root), Ledger: filepath.Join(t.TempDir(), "ledger")}
	}
	a := store(`{"input":90,"cacheRead":10,"cacheWrite":0}`)
	b := store(`{"input":2,"cacheRead":8,"cacheWrite":0}`)
	read := func(sources ...session.DashboardSource) session.ActivityWindow {
		w, _, err := (session.ActivityCache{}).RefreshSources(t.Context(), sources, now, nil)
		require.NoError(t, err)
		return w
	}
	w := read(a, b)
	s := w.Stats
	require.Thatf(t, w.Counts[w.TodayIndex] == 2 && s.TodayTurns == 2 && s.TodaySessions == 2 && s.TodayProjects == 1 && len(s.ByWeeks) > 0 && s.ByWeeks[0] == (session.ActivityTotals{Sessions: 2, Projects: 1}) && s.CacheHit != nil && *s.CacheHit == 18.0/110, "combined stores: heatmap=%d stats=%+v", w.Counts[w.TodayIndex], s)
	require.That(t, reflect.DeepEqual(w, read(b, a)), "reordering or replaying sources changed the window")
	first := read(a)
	require.That(t, first.Counts[w.TodayIndex] == 1 && first.Stats.Input == 90, "second store bled into first ledger")

	// A single failed source must not publish a partial replacement.
	bad := session.DashboardSource{Ledger: t.TempDir(), Reader: codexActivity(func(context.Context) (string, error) { return "", os.ErrPermission })}
	_, _, err := (session.ActivityCache{}).RefreshSources(t.Context(), []session.DashboardSource{a, bad}, now, func(session.ActivityWindow) error {
		t.Fatal("published a partial snapshot")
		return nil
	})
	require.That(t, errors.Is(err, os.ErrPermission), "discarded failed identity check")
}

func TestDashboardToolProjectionReceiptsAreSourceLocal(t *testing.T) {
	t.Parallel()
	now := codexScanNow
	root := t.TempDir()
	activityFixture(t, root, "p", "one", "", `{"type":"message","id":"id","timestamp":"`+now.Format(time.RFC3339)+`","message":{"role":"toolResult","toolName":"build","toolCallId":"call","details":{"done":true}}}`)
	other := t.TempDir()
	writeSessionFixture(t, other, "rollout-one", []byte(codexLine(now, "session_meta", `{"id":"thread"}`)+codexLine(now, "event_msg", `{"type":"user_message"}`)))
	projected := session.DashboardSource{Reader: piSource(root), Ledger: t.TempDir()}
	plain := session.DashboardSource{Reader: codexSource(other), Ledger: t.TempDir()}
	read := func(src session.DashboardSource, rev string, files, turns int) {
		t.Helper()
		readTool := func(tool, call string, details json.RawMessage) []session.ToolActivity {
			require.That(t, tool == "build" && call == "call" && string(details) == `{"done":true}`, "lost tool identity")
			if rev == "off" {
				return nil
			}
			return []session.ToolActivity{{ID: "task", Turns: 2, Model: "m", Usage: json.RawMessage(`{"output":5}`)}}
		}
		cache := session.ActivityCache{ToolActivity: func(kind string) session.ToolProjection {
			require.That(t, kind == "pi", "unexpected tool projection", kind)
			return session.ToolProjection{Read: readTool, Revision: rev}
		}}
		w, next, err := cache.RefreshSources(t.Context(), []session.DashboardSource{src}, now, nil)
		require.NoError(t, err)
		require.Thatf(t, next.ScannedCount() == files && w.Stats.TodayTurns == turns, "revision %q: read %d files, counted %d turns", rev, next.ScannedCount(), w.Stats.TodayTurns)
		if turns == 2 {
			require.That(t, w.Stats.Output == 5, "recharged delegated usage", w.Stats)
		}
	}
	read(projected, "off", 1, 0)
	read(plain, "off", 1, 1)
	read(projected, "on", 1, 2)
	read(projected, "on", 0, 2)
	read(plain, "on", 0, 1)
	read(projected, "off", 1, 2)
}

func TestDashboardRolloutReceipts(t *testing.T) {
	t.Parallel()
	now := codexScanNow
	tomorrow := now.AddDate(0, 0, 1)
	root := t.TempDir()
	raw := codexLine(now, "session_meta", `{"id":"session","cwd":"/work"}`) +
		codexLine(now, "event_msg", `{"type":"user_message"}`) +
		codexLine(tomorrow, "event_msg", `{"type":"user_message"}`)
	path := writeSessionFixture(t, root, "a/rollout-one", []byte(raw))
	src := session.DashboardSource{Ledger: t.TempDir(), Reader: codexSource(root)}
	read := func(at time.Time, files int) session.ActivityWindow {
		w, cache, err := (session.ActivityCache{}).RefreshSources(t.Context(), []session.DashboardSource{src}, at, nil)
		require.NoError(t, err)
		require.Thatf(t, cache.ScannedCount() == files && w.Stats.TodayTurns == 1, "%d files read, %+v", cache.ScannedCount(), w.Stats)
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
	t.Parallel()
	now := time.Date(2026, 5, 12, 11, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name                string
		parentAt            time.Time
		incremental, remove bool
	}{
		{"same-day", now.Add(-time.Minute), false, false},
		{"cross-day", now.Add(-24 * time.Hour), false, false},
		{"saved-parent", now.Add(-24 * time.Hour), true, false},
		{"deleted-parent", now.Add(-24 * time.Hour), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			src := session.DashboardSource{Ledger: t.TempDir(), Reader: codexSource(root)}
			read := func(files int) session.ActivityWindow {
				w, c, err := (session.ActivityCache{}).RefreshSources(t.Context(), []session.DashboardSource{src}, now, nil)
				require.NoError(t, err)
				require.Thatf(t, c.ScannedCount() == files, "reparsed %d files, want %d", c.ScannedCount(), files)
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
			parent := writeSessionFixture(t, root, "rollout-z-parent", []byte(codexLine(tc.parentAt, "session_meta", `{"id":"parent"}`)+common(tc.parentAt)))
			files := 2
			if tc.incremental {
				read(1)
				if tc.remove {
					require.NoError(t, os.Remove(parent))
				}
				files = 1
			}
			writeSessionFixture(t, root, "rollout-a-child", []byte(
				codexLine(now, "session_meta", `{"id":"child","forked_from_id":"parent"}`)+common(now)+
					codexLine(now, "turn_context", `{"turn_id":"branch","model":"m"}`)+
					codexLine(now, "event_msg", `{"type":"user_message"}`)+
					codexLine(now, "event_msg", `{"type":"token_count","info":{"last_token_usage":{"output_tokens":3}}}`)))
			w := read(files)
			tools := 0
			if session.ActivityDay(tc.parentAt) == session.ActivityDay(now) {
				tools = 1
			}
			s := w.Stats
			require.Thatf(t, w.Counts[w.TodayIndex-1] == 1-tools && w.Counts[w.TodayIndex] == 1+tools && s.TodayTurns == 1+tools && s.TodayTools == tools && s.Output == 11 && reflect.DeepEqual(s.Models, []session.ActivityCount{{Name: "m", Count: 2}}), "fork replayed parent work: %+v", s)
			require.That(t, reflect.DeepEqual(w, read(0)), "receipt replay changed fork totals")
		})
	}
}

func TestDashboardRolloutWalkChecksIdentity(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := func(context.Context) (string, error) { return root, nil }
	file := writeSessionFixture(t, root, "2026/04/18/rollout-a", nil)
	writeSessionFixture(t, root, "2026/04/18/not-rollout", nil)
	require.NoError(t, os.WriteFile(file+".bak", nil, 0600))
	require.NoError(t, os.Symlink(file, filepath.Join(root, "sessions", "rollout-link.jsonl")))
	require.NoError(t, os.Symlink(filepath.Dir(file), filepath.Join(root, "sessions", "link")))
	var seen []string
	err := codexActivity(home).Walk(t.Context(), func(name string, _ *os.File, _ os.FileInfo) error {
		seen = append(seen, name)
		return nil
	})
	require.NoError(t, err)
	require.Thatf(t, reflect.DeepEqual(seen, []string{"2026/04/18/rollout-a.jsonl"}), "unexpected rollouts %v", seen)

	err = codexActivity(home).Walk(t.Context(), func(_ string, _ *os.File, _ os.FileInfo) error {
		require.NoError(t, os.Rename(file, file+".old"))
		return os.WriteFile(file, nil, 0600)
	})
	require.That(t, err != nil, "accepted a rollout replaced mid-read")
}
