package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func directorySession(t *testing.T, root, name, cwd string, modified time.Time) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"type": "session", "cwd": cwd})
	require.NoError(t, err)
	path := writeSessionFixture(t, root, name, append(raw, '\n'))
	require.NoError(t, os.Chtimes(path, modified, modified))
	return path
}

func TestRecentDirectoriesOrderLimitAndDeduplicate(t *testing.T) {
	root := t.TempDir()
	base := time.Unix(1700000000, 0)
	dirs := make([]string, 12)
	for i := range dirs {
		dirs[i] = filepath.Join(t.TempDir(), fmt.Sprintf("project-%02d", i))
		require.NoError(t, os.Mkdir(dirs[i], 0700))
		directorySession(t, root, fmt.Sprintf("bucket/%02d", len(dirs)-i), dirs[i], base.Add(time.Duration(i)*time.Second))
	}
	// A newer session for the first cwd wins; an older spelling of the last
	// cwd must neither duplicate it nor replace its more recent timestamp.
	directorySession(t, root, "new-first", dirs[0], base.Add(20*time.Second))
	directorySession(t, root, "old-last", dirs[11]+string(filepath.Separator)+".", base.Add(-time.Hour))
	want := []string{dirs[0]}
	for i := len(dirs) - 1; i > 0; i-- {
		want = append(want, dirs[i])
	}
	for _, limit := range []int{1, 10, 100} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			got, err := RecentDirectories(root, limit)
			require.NoError(t, err)
			expected := want[:min(limit, len(want))]
			require.Thatf(t, reflect.DeepEqual(got, expected), "got %v, want %v", got, expected)
		})
	}
}

func TestRecentDirectoriesTieOrder(t *testing.T) {
	root, projects := t.TempDir(), t.TempDir()
	when := time.Unix(1700000000, 123456789)
	want := []string{filepath.Join(projects, "a"), filepath.Join(projects, "b")}
	for i, cwd := range want {
		require.NoError(t, os.Mkdir(cwd, 0700))
		// Session filename ordering deliberately opposes cwd ordering.
		directorySession(t, root, fmt.Sprint(2-i), cwd, when)
	}
	got, err := RecentDirectories(root, 10)
	require.Thatf(t, err == nil && reflect.DeepEqual(got, want), "got %v, %v; want %v", got, err, want)
}

func TestRecentDirectoriesSkipInvalidHeadersAndDirectories(t *testing.T) {
	root, cwd, invalidCwd := t.TempDir(), t.TempDir(), t.TempDir()
	when := time.Unix(1700000000, 0)
	valid := directorySession(t, root, "valid", cwd, when)
	// A final header without a newline is valid too.
	raw, err := os.ReadFile(valid)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(valid, raw[:len(raw)-1], 0600))
	directorySession(t, root, "missing", filepath.Join(root, "deleted-project"), when)
	file := filepath.Join(root, "not-a-directory")
	require.NoError(t, os.WriteFile(file, []byte("file"), 0600))
	directorySession(t, root, "file-cwd", file, when)
	directorySession(t, root, "empty-cwd", "", when)
	directorySession(t, root, "relative-cwd", ".", when)
	for name, header := range map[string]string{
		"malformed":  "{broken json\n",
		"wrong-type": `{"type":"message","cwd":` + fmt.Sprintf("%q", invalidCwd) + "}\n",
		"oversized":  `{"type":"session","cwd":` + fmt.Sprintf("%q", invalidCwd) + `,"padding":"` + strings.Repeat("x", 70*1024) + "\"}\n",
	} {
		writeSessionFixture(t, root, name, []byte(header))
	}
	got, err := RecentDirectories(root, 10)
	require.Thatf(t, err == nil && reflect.DeepEqual(got, []string{cwd}), "got %v, %v; want only %s", got, err, cwd)
}

func TestRecentDirectoriesSkipSessionSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	cwd := t.TempDir()
	when := time.Unix(1700000000, 0)
	directorySession(t, root, "valid", cwd, when)
	external := directorySession(t, outside, "external", t.TempDir(), when.Add(time.Hour))
	for source, target := range map[string]string{
		external:               filepath.Join(root, "sessions", "linked.jsonl"),
		filepath.Dir(external): filepath.Join(root, "sessions", "linked-dir"),
	} {
		if err := os.Symlink(source, target); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	got, err := RecentDirectories(root, 10)
	require.Thatf(t, err == nil && reflect.DeepEqual(got, []string{cwd}), "got %v, %v; symlinked sessions must be ignored", got, err)
	linkedRoot := t.TempDir()
	require.NoError(t, os.Symlink(filepath.Join(outside, "sessions"), filepath.Join(linkedRoot, "sessions")))
	got, err = RecentDirectories(linkedRoot, 10)
	require.Thatf(t, err == nil && len(got) == 0, "symlinked sessions root: %v, %v", got, err)
}

func TestRecentDirectoriesDoesNotScanMessageBodies(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	path := directorySession(t, root, "huge-body", cwd, time.Now())
	// A sparse malformed body larger than the normal session record limit
	// proves discovery does not parse or scan subsequent message records.
	require.NoError(t, os.Truncate(path, 128*1024*1024))
	const sessionFiles, headerBytes, slackBytes = 1, 64 * 1024, 8 * 1024
	before := processReadBytes(t)
	got, err := RecentDirectories(root, 10)
	read := processReadBytes(t) - before
	t.Logf("RecentDirectories read %d bytes", read)
	require.Thatf(t, err == nil && reflect.DeepEqual(got, []string{cwd}), "got %v, %v; only the small header should be read", got, err)
	require.Thatf(t, read <= sessionFiles*headerBytes+slackBytes, "read %d bytes; want at most %d (%d session file(s) x 64 KiB header + 8 KiB slack)", read, sessionFiles*headerBytes+slackBytes, sessionFiles)
}

// processReadBytes returns the bytes this process has passed through read
// system calls (rchar), including sparse file holes that never reach disk.
func processReadBytes(t *testing.T) int64 {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skipf("read-volume check needs Linux /proc/self/io; GOOS=%s", runtime.GOOS)
	}
	raw, err := os.ReadFile("/proc/self/io")
	if err != nil {
		t.Fatalf("read /proc/self/io: %v", err)
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "rchar:"); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				t.Fatalf("parse rchar %q: %v", line, err)
			}
			return n
		}
	}
	t.Fatalf("/proc/self/io has no rchar field: %q", raw)
	return 0
}

func TestRecentDirectoriesMissingAndInvalidRoot(t *testing.T) {
	root := t.TempDir()
	got, err := RecentDirectories(root, 10)
	require.Thatf(t, err == nil && len(got) == 0, "missing history: %v, %v", got, err)
	file := filepath.Join(root, "agent-file")
	require.NoError(t, os.WriteFile(file, []byte("not an agent directory"), 0600))
	if _, err := RecentDirectories(file, 10); err == nil {
		t.Fatal("unexpected traversal error was hidden")
	}
	for _, limit := range []int{0, -1} {
		got, err := RecentDirectories(file, limit)
		require.Thatf(t, err == nil && len(got) == 0, "limit %d should not traverse: %v, %v", limit, got, err)
	}
}
