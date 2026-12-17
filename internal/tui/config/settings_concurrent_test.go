package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestProfileWriterProcess(t *testing.T) {
	if os.Getenv("MOGU_TEST_PROFILE_WRITER") != "1" {
		return
	}
	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	require.NoError(t, AddVerifiedDaemon("ws://second", "Second", "fixture-second", true))
}

func TestProfileRollbackPreservesOtherProcess(t *testing.T) {
	bookmarkDir(t)
	require.NoError(t, AddVerifiedDaemon("ws://old", "Old", "fixture-old", true))
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestProfileWriterProcess$")
	cmd.Env = append(os.Environ(), "MOGU_TEST_PROFILE_WRITER=1", "GORACE=atexit_sleep_ms=0")
	ready, err := cmd.StdoutPipe()
	require.NoError(t, err)
	done := make(chan error, 1)
	failure := errors.New("disk full")
	original := commitPrefs
	t.Cleanup(func() { commitPrefs = original })
	commitPrefs = func(map[string]any) error {
		// Pause between writing the token and rolling it back. The other
		// TUI must not observe this as an opportunity to edit either file.
		require.NoError(t, cmd.Start())
		_, err = io.ReadFull(ready, make([]byte, 1))
		require.NoError(t, err)
		go func() { done <- cmd.Wait() }()
		select {
		case e := <-done:
			t.Error("another process wrote while the failed edit still owned the preferences")
			done <- e
		case <-time.After(150 * time.Millisecond):
		}
		return failure
	}
	err = AddVerifiedDaemon("ws://failed", "Failed", "fixture-failed", true)
	require.That(t, errors.Is(err, failure), "expected injected commit failure", err)
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("other TUI blocked")
	}
	for url, want := range map[string]string{"ws://old": "fixture-old", "ws://second": "fixture-second", "ws://failed": ""} {
		got, err := SavedDaemonToken(url)
		require.That(t, err == nil && got == want, "incorrect credential after rollback", url, err)
	}
	names, err := DaemonAliases()
	require.That(t, err == nil && len(names) == 2 && names["ws://second/ws"] == "Second" && names["ws://old/ws"] == "Old", "missing alias", err)
}

func TestConcurrentRouteAndProfileEdits(t *testing.T) {
	bookmarkDir(t)
	const writers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			<-start
			key := fmt.Sprintf("test%d", i)
			if err := AddVerifiedDaemon("ws://"+key, key, "fixture-"+key, true); err != nil {
				t.Error(err)
			}
			if err := RouteThinking.Save(new(map[string]string), key, "high"); err != nil {
				t.Error(err)
			}
			if err := SetDaemonFollowAtStartup("ws://"+key, true); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	list, err := ReadPreferences().DaemonBookmarks()
	require.NoError(t, err)
	names, err := DaemonAliases()
	require.NoError(t, err)
	follow, err := ReadPreferences().DaemonFollowAtStartup()
	require.NoError(t, err)
	levels, err := RouteThinking.read()
	require.NoError(t, err)
	require.Thatf(t, len(list) == writers && len(names) == writers && len(follow) == writers && len(levels) == writers, "lost updates: bookmarks %d, aliases %d, startup %d, routes %d", len(list), len(names), len(follow), len(levels))
}

func TestRouteIOErrorKeepsSessionChoice(t *testing.T) {
	dir := bookmarkDir(t)
	local := map[string]string{"key": "normal"}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "tui.json"), 0700))
	err := RouteSpeed.Save(&local, "key", "fast")
	require.That(t, err != nil && local["key"] == "fast", "I/O failure lost the session choice", err)
}

func TestRouteCommitErrorKeepsSavedChoice(t *testing.T) {
	bookmarkDir(t)
	var local map[string]string
	require.NoError(t, RouteSpeed.Save(&local, "key", "normal"))
	original := commitPrefs
	t.Cleanup(func() { commitPrefs = original })
	failure := errors.New("disk full")
	commitPrefs = func(map[string]any) error { return failure }
	require.That(t, errors.Is(RouteSpeed.Save(&local, "key", "fast"), failure), "lost write error")
	saved, err := RouteSpeed.read()
	require.That(t, err == nil && saved["key"] == "normal" && local["key"] == "fast", "failed save changed the file or lost the session choice", err)

	commitPrefs = original
	require.NoError(t, RouteSpeed.Save(&local, "other", "fast"))
	require.That(t, local["key"] == "fast" && local["other"] == "fast", "saving another route lost the session choice", local)
	saved, err = RouteSpeed.read()
	require.That(t, err == nil && saved["key"] == "normal" && saved["other"] == "fast", "saving another route persisted the failed edit", saved, err)
}
