package session

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestActivityLedgerRepairsLegacyUsageWithoutRecounting(t *testing.T) {
	root, ledger := t.TempDir(), t.TempDir()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	activityFixture(t, root, "p", "s", "", dashboardAssistant("a", now, "model", `{"input":3,"output":2,"cacheRead":7,"cacheWrite":0}`), dashboardAssistant("unmetered", now, "model", "null"))
	scan := func() ActivityWindow {
		w, _, err := (ActivityCache{}).RefreshDashboard(context.Background(), root, ledger, now, nil)
		require.NoError(t, err)
		return w
	}
	scan()
	path := filepath.Join(ledger, strconv.Itoa(activityDay(now))+".json")
	shard, _, err := loadShard(path)
	require.NoError(t, err)
	for key, event := range shard.Events {
		if event.Usage != nil {
			event.Usage = &dashboardUsage{}
			shard.Events[key] = event
		}
	}
	require.NoError(t, saveLedgerJSON(path, shard))
	// Existing files were already receipted by the version that lost presence.
	require.NoError(t, os.Rename(filepath.Join(ledger, "sources-v4.json"), filepath.Join(ledger, "sources.json")))
	for i := 0; i < 2; i++ {
		s := scan().Stats
		require.Thatf(t, s.Input == 3 && s.Output == 2 && s.CacheRead == 7 && s.TokenKnown == AllTokenFields && s.CacheHit != nil && *s.CacheHit == 0.7 && len(s.Models) == 1 && s.Models[0].Count == 2, "repair pass %d: %+v", i, s)
	}
}

func TestActivityLedgerBackfillsOlderWeeks(t *testing.T) {
	root, ledger := t.TempDir(), t.TempDir()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -30*7)
	activityFixture(t, root, "p", "s", "",
		activityEntry("old", old.Format(time.RFC3339), "user", "old"),
		activityEntry("recent", now.Format(time.RFC3339), "user", "recent"))
	scan := func() ActivityWindow {
		w, _, err := (ActivityCache{}).RefreshDashboard(context.Background(), root, ledger, now, nil)
		require.NoError(t, err)
		return w
	}
	scan()
	// Simulate a 26-week ledger: the source is unchanged but its old shard was pruned.
	require.NoError(t, os.Rename(filepath.Join(ledger, "sources-v4.json"), filepath.Join(ledger, "sources-v2.json")))
	require.NoError(t, os.Remove(filepath.Join(ledger, strconv.Itoa(activityDay(old))+".json")))
	for range 2 {
		w := scan()
		require.That(t, w.Counts[w.TodayIndex-30*7] == 1 && w.Counts[w.TodayIndex] == 1, "missing or duplicate activity after upgrade")
	}
}

func TestActivityLedgerSurvivesRewriteRemovalRestartAndExpiry(t *testing.T) {
	ctx, root, ledger := context.Background(), t.TempDir(), t.TempDir()
	now := time.Date(2026, 4, 18, 12, 0, 0, 0, time.UTC)
	p := activityEntry("private-id", now.Format(time.RFC3339Nano), "user", "private-body")
	a := dashboardAssistant("assistant-id", now, "real-model", `{"input":2,"output":3,"cacheRead":4,"cacheWrite":0}`)
	path := activityFixture(t, root, "a", "s", "", p, a)
	scan := func(cache ActivityCache, at time.Time) (ActivityWindow, ActivityCache) {
		w, c, e := cache.RefreshDashboard(ctx, root, ledger, at, nil)
		require.NoError(t, e)
		return w, c
	}
	first, cache := scan(ActivityCache{}, now)
	s := first.Stats
	require.Thatf(t, s.TodayTurns == 1 && s.TodaySessions == 1 && s.TodayProjects == 1 && s.TodayTools == 2 && s.TokenKnown == AllTokenFields && s.Input == 2 && s.CacheRead == 4, "first: %+v", s)
	// A cold process only needs source receipts and the ledger for unchanged files.
	same, skip := scan(ActivityCache{}, now)
	require.That(t, len(skip.files) == 0 && reflect.DeepEqual(s, same.Stats), "cold replay read unchanged source or altered stats")
	b := activityEntry("second", now.Format(time.RFC3339Nano), "user", "addition")
	activityFixture(t, root, "a", "s", "", b)
	onlyNew, cache := scan(cache, now)
	require.That(t, onlyNew.Stats.TodayTurns == 2 && onlyNew.Stats.Input == 2, "truncation lost completed observations")
	file, e := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	require.NoError(t, e)
	_, e = file.WriteString(p + "\n" + activityEntry("third", now.Format(time.RFC3339Nano), "user", "append") + "\n")
	file.Close()
	require.NoError(t, e)
	appended, _ := scan(cache, now)
	require.That(t, appended.Stats.TodayTurns == 3, "append/reimport double counted")
	require.NoError(t, os.Remove(path))
	kept, _ := scan(ActivityCache{}, now)
	require.That(t, reflect.DeepEqual(kept, appended), "same day delete changed published history")
	tomorrow, _ := scan(ActivityCache{}, now.AddDate(0, 0, 1))
	s = tomorrow.Stats
	require.Thatf(t, tomorrow.Counts[tomorrow.TodayIndex-1] == 3 && s.TodayTurns == 0 && s.TodayTools == 0 && s.TokenKnown == AllTokenFields && s.CacheRead == 4 && s.Output == 3 && s.Models[0] == (ActivityCount{"real-model", 1}) && s.Projects[0] == (ActivityCount{"/a", 3}) && *s.ActivityTotals == (ActivityTotals{1, 1}), "restart after deletion: %+v", s)
	activityFixture(t, root, "b", "fork", path, p, a)
	dup, _ := scan(ActivityCache{}, now.AddDate(0, 0, 1))
	require.That(t, reflect.DeepEqual(dup, tomorrow), "fork resurrected events")
	expired, _ := scan(ActivityCache{}, now.AddDate(0, 0, 7))
	require.That(t, !(expired.Stats.UsageRecorded) && expired.Stats.TokenKnown == 0 && len(expired.Stats.Projects) == 0 && len(expired.Stats.Models) == 0, "7d expiry changed wrong metric")
	dayFile := filepath.Join(ledger, strconv.Itoa(activityDay(now))+".json")
	data, e := os.ReadFile(dayFile)
	require.That(t, e == nil && !(strings.Contains(string(data), "private-")) && !(strings.Contains(string(data), "assistant-id")) && !(strings.Contains(string(data), path)), "sensitive material or missing shard", e)
	end, _ := scan(ActivityCache{}, now.AddDate(0, 0, ActivityDays+7))
	require.That(t, len(end.Stats.Models) == 0 && end.Counts == ([ActivityDays]int{}), "expired observations contributed")
	if _, e = os.Stat(dayFile); !os.IsNotExist(e) {
		t.Fatal("old shard retained", e)
	}
}

func TestActivityLedgerMigratedForkOfDeletedLegacySession(t *testing.T) {
	root, ledger, now := t.TempDir(), t.TempDir(), time.Now().UTC()
	prompt := activityEntry("", now.Format(time.RFC3339Nano), "user", "private prompt")
	assistant := dashboardAssistant("", now, "model", `{"input":5,"output":0,"cacheRead":0,"cacheWrite":0}`)
	path := activityFixture(t, root, "parent", "s", "", prompt, assistant)
	scan := func() ActivityWindow {
		w, _, err := (ActivityCache{}).RefreshDashboard(context.Background(), root, ledger, now, nil)
		require.NoError(t, err)
		return w
	}
	original := scan()
	require.NoError(t, os.Remove(path))
	activityFixture(t, root, "fork", "s", path, strings.Replace(prompt, `"id":""`, `"id":"new-p"`, 1), strings.Replace(assistant, `"id":""`, `"id":"new-a"`, 1))
	got := scan()
	require.Thatf(t, reflect.DeepEqual(got, original), "migrated copies were counted twice: %+v", got.Stats)
}

func TestActivityLedgerWaitHonorsCancel(t *testing.T) {
	dir := t.TempDir()
	release, err := activityLock(context.Background(), filepath.Join(dir, "ledger.lock"))
	require.NoError(t, err)
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, _, err = (ActivityCache{}).RefreshDashboard(ctx, t.TempDir(), dir, time.Now(), nil)
	require.That(t, err == context.DeadlineExceeded, err)
}

func TestActivityLedgerConcurrentMergeAndCorruption(t *testing.T) {
	ledger, now := t.TempDir(), time.Now().UTC()
	roots := []string{t.TempDir(), t.TempDir()}
	var wg sync.WaitGroup
	for i, r := range roots {
		activityFixture(t, r, "p", "s", "", activityEntry(strconv.Itoa(i), now.Format(time.RFC3339Nano), "user", "different"))
		wg.Add(1)
		go func(root string) {
			defer wg.Done()
			_, _, e := (ActivityCache{}).RefreshDashboard(context.Background(), root, ledger, now, nil)
			if e != nil {
				t.Error(e)
			}
		}(r)
	}
	wg.Wait()
	w, _, e := (ActivityCache{}).RefreshDashboard(context.Background(), t.TempDir(), ledger, now, nil)
	require.Thatf(t, e == nil && w.Stats.TodayTurns == 2, "lost concurrent update: %v %+v", e, w.Stats)
	shard := filepath.Join(ledger, strconv.Itoa(activityDay(now))+".json")
	require.NoError(t, os.WriteFile(shard, []byte(`{"events":`), 0600))
	_, _, e = (ActivityCache{}).RefreshDashboard(context.Background(), roots[0], ledger, now, func(ActivityWindow) error { t.Fatal("published corrupt ledger"); return nil })
	require.That(t, e != nil, "corruption ignored")
	b, _ := os.ReadFile(shard)
	require.That(t, string(b) == `{"events":`, "overwrote corrupt shard")
}

func TestActivityLedgerCountsOnlyEventsOnLateDiscovery(t *testing.T) {
	now := time.Now().UTC()
	ledger, root := t.TempDir(), t.TempDir()
	path := filepath.Join(ledger, strconv.Itoa(activityDay(now)-1)+".json")
	require.NoError(t, os.WriteFile(path, []byte(`{"events":{},"legacy":4}`), 0600))
	scan := func() *ActivityWindow {
		w, _, e := (ActivityCache{}).RefreshDashboard(context.Background(), root, ledger, now, nil)
		require.NoError(t, e)
		return &w
	}
	w := scan()
	require.That(t, w.Counts[w.TodayIndex-1] == 0 && len(w.Stats.Projects) == 0, "counted activity without events")
	var entries []string
	for i := 0; i < 5; i++ {
		entries = append(entries, activityEntry(strconv.Itoa(i), now.AddDate(0, 0, -1).Format(time.RFC3339Nano), "user", "late"))
	}
	activityFixture(t, root, "p", "old", "", entries...)
	w = scan()
	require.That(t, w.Counts[w.TodayIndex-1] == 5 && len(w.Stats.Projects) == 1 && w.Stats.Projects[0].Count == 5, "late events not counted exactly once")
}

func TestActivityLedgerMergesEveryCopyWhenLegacyParentArrivesLate(t *testing.T) {
	root, now := t.TempDir(), time.Date(2026, 4, 18, 12, 0, 0, 0, time.UTC)
	prompt := activityEntry("", now.Format(time.RFC3339Nano), "user", "private prompt")
	assistant := dashboardAssistant("", now, "model", `{"input":5,"output":0,"cacheRead":0,"cacheWrite":0}`)
	scan := func(ledger string) ActivityWindow {
		t.Helper()
		w, _, err := (ActivityCache{}).RefreshDashboard(context.Background(), root, ledger, now, nil)
		require.NoError(t, err)
		return w
	}
	check := func(stage string, w ActivityWindow, n int) {
		t.Helper()
		s := w.Stats
		require.Thatf(t, w.Counts[w.TodayIndex] == n && s.TodayTurns == n && s.TodayTools == 2*n && s.Input == int64(5*n) && len(s.Models) == 1 && s.Models[0].Count == n, "%s: want %d event(s), got turns=%d stats=%+v", stage, n, w.Counts[w.TodayIndex], s)
	}
	// Migrated copies get new entry IDs. Their ID-less parent is not on disk yet.
	parent := filepath.Join(root, "sessions", "parent", "s.jsonl.jsonl") // activityFixture's spelling
	for _, name := range []string{"a", "b", "c"} {
		activityFixture(t, root, "fork-"+name, "s", parent,
			strings.Replace(prompt, `"id":""`, `"id":"prompt-`+name+`"`, 1), strings.Replace(assistant, `"id":""`, `"id":"reply-`+name+`"`, 1))
	}
	ledger := t.TempDir()
	check("copies without a known parent stay independent", scan(ledger), 3)
	got := activityFixture(t, root, "parent", "s", "", prompt, assistant)
	require.Thatf(t, got == parent, "fixture path %s, want %s", got, parent)
	// Only the parent is replayed: the copies are already receipted.
	check("late parent", scan(ledger), 1)
	check("replay", scan(ledger), 1)
	check("rebuilt ledger", scan(t.TempDir()), 1)
	shard, _, err := loadShard(filepath.Join(ledger, strconv.Itoa(activityDay(now))+".json"))
	require.Thatf(t, err == nil && len(shard.Events) == 2 && len(shard.Awaiting) == 0 && len(shard.AwaitingMore) == 0, "merged shard: events=%d awaiting=%d more=%d err=%v", len(shard.Events), len(shard.Awaiting), len(shard.AwaitingMore), err)
}

// A shard written before copies were tracked keeps the extra copy's event. It
// is folded into the parent's event the next time that copy is replayed.
func TestActivityLedgerFoldsStoredCopyOnReplay(t *testing.T) {
	stamp := time.Date(2026, 4, 18, 12, 0, 0, 0, time.UTC)
	usage := func(input int64, known TokenFields) *dashboardUsage {
		return &dashboardUsage{Values: [4]int64{input}, Known: known}
	}
	kept := observedEvent{Stamp: stamp, Session: "first", Assistant: true}
	shard := activityShard{
		Events:  map[string]observedEvent{"first": kept, "copy": {Stamp: stamp, Session: "second", Assistant: true, Calls: 2, Usage: usage(5, TokenInput)}},
		Aliases: map[string]string{"parent": "first"},
	}
	replay := observation{key: "copy", parentAlias: "parent", e: shard.Events["copy"]}
	require.That(t, shard.merge(replay), "fold did not mark the shard dirty")
	got, exists := shard.Events["first"]
	_, orphan := shard.Events["copy"]
	require.Thatf(t, !(orphan) && exists && len(shard.Events) == 1, "copy still stored separately: %+v", shard.Events)
	require.Thatf(t, got.Session == "first" && got.Calls == 2 && got.Usage != nil && got.Usage.Values[0] == 5 && shard.Aliases["copy"] == "first", "folded event: %+v aliases=%v", got, shard.Aliases)
	require.That(t, !shard.merge(replay) && len(shard.Events) == 1 && shard.Events["first"].Calls == 2, "second replay changed the merged event")
}

func TestActivityLedgerToolCallsFollowTimezoneChange(t *testing.T) {
	// 23:30 is yesterday for the first scan and today two hours further east.
	for _, tc := range []struct{ name, first, second string }{
		{"receipts reused", "Local", "Local"}, // time.Local keeps its name across a system timezone change
		{"sources replayed", "before", "after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, ledger := t.TempDir(), t.TempDir()
			now := time.Date(2026, 4, 18, 1, 0, 0, 0, time.FixedZone(tc.first, 0))
			moved := now.In(time.FixedZone(tc.second, 2*3600))
			activityFixture(t, root, "p", "s", "", dashboardAssistant("reply", now.Add(-90*time.Minute), "model", `{"input":1}`))
			scan := func(dir string, at time.Time) *DashboardStats {
				t.Helper()
				w, _, err := (ActivityCache{}).RefreshDashboard(context.Background(), root, dir, at, nil)
				require.NoError(t, err)
				return w.Stats
			}
			s := scan(ledger, now)
			require.Thatf(t, s.TodayTools == 0 && s.TodaySessions == 0, "yesterday's calls counted today: %+v", s)
			rebuilt := scan(t.TempDir(), moved)
			got := scan(ledger, moved)
			require.Thatf(t, got.TodayTools == 2 && got.TodayTools == rebuilt.TodayTools && got.TodaySessions == rebuilt.TodaySessions, "persistent ledger: %+v, rebuilt: %+v", got, rebuilt)
		})
	}
	// A shard stored by a reader that skipped the count is repaired on replay.
	root, ledger := t.TempDir(), t.TempDir()
	now := time.Date(2026, 4, 18, 1, 0, 0, 0, time.FixedZone("before", 0))
	activityFixture(t, root, "p", "s", "", dashboardAssistant("reply", now.Add(-90*time.Minute), "model", `{"input":1}`))
	if _, _, err := (ActivityCache{}).RefreshDashboard(context.Background(), root, ledger, now, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ledger, strconv.Itoa(activityDay(now.Add(-90*time.Minute)))+".json")
	shard, _, err := loadShard(path)
	require.Thatf(t, err == nil && len(shard.Events) == 1, "shard: %+v, %v", shard, err)
	for key, event := range shard.Events {
		event.Calls = 0
		shard.Events[key] = event
	}
	require.NoError(t, saveLedgerJSON(path, shard))
	moved := now.In(time.FixedZone("after", 2*3600))
	for i := 0; i < 2; i++ {
		w, _, err := (ActivityCache{}).RefreshDashboard(context.Background(), root, ledger, moved, nil)
		require.Thatf(t, err == nil && w.Stats.TodayTools == 2, "repair pass %d: %+v, %v", i, w.Stats, err)
	}
}
