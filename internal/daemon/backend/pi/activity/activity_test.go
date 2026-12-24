package activity

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSourceWalkRootVerificationAndSymlinks(t *testing.T) {
	root := t.TempDir()
	// Missing agent dir and missing sessions subdir are valid empty scans.
	require.NoError(t, Source{AgentDir: filepath.Join(root, "absent")}.Walk(t.Context(), func(string, *os.File, os.FileInfo) error {
		t.Fatal("unexpected visit on missing agent dir")
		return nil
	}))
	agent := filepath.Join(root, "agent")
	require.NoError(t, os.Mkdir(agent, 0700))
	require.NoError(t, Source{AgentDir: agent}.Walk(t.Context(), func(string, *os.File, os.FileInfo) error {
		t.Fatal("unexpected visit on missing sessions dir")
		return nil
	}))

	// Symlinked sessions directory is skipped without error.
	target := filepath.Join(root, "outside")
	require.NoError(t, os.Mkdir(target, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(target, "a.jsonl"), nil, 0600))
	sessions := filepath.Join(agent, "sessions")
	if err := os.Symlink(target, sessions); err == nil {
		require.NoError(t, Source{AgentDir: agent}.Walk(t.Context(), func(string, *os.File, os.FileInfo) error {
			t.Fatal("followed symlinked sessions directory")
			return nil
		}))
		require.NoError(t, os.Remove(sessions))
	}

	// Real sessions dir: skips symlinked .jsonl, visits regular .jsonl with full path.
	require.NoError(t, os.Mkdir(sessions, 0700))
	file := filepath.Join(sessions, "valid.jsonl")
	require.NoError(t, os.WriteFile(file, []byte("{}\n"), 0600))
	_ = os.Symlink(filepath.Join(target, "a.jsonl"), filepath.Join(sessions, "link.jsonl"))
	var visited []string
	require.NoError(t, Source{AgentDir: agent}.Walk(t.Context(), func(path string, _ *os.File, _ os.FileInfo) error {
		visited = append(visited, path)
		return nil
	}))
	require.That(t, len(visited) == 1 && visited[0] == file, visited)

	// Swapping sessions directory mid-walk fails verification.
	alt := filepath.Join(agent, "sessions-alt")
	require.NoError(t, os.Mkdir(alt, 0700))
	err := Source{AgentDir: agent}.Walk(t.Context(), func(string, *os.File, os.FileInfo) error {
		require.NoError(t, os.Rename(sessions, sessions+".old"))
		return os.Rename(alt, sessions)
	})
	require.That(t, err != nil, "accepted sessions directory swap mid-walk")
}

func TestDecodeCapsCompactBufferCapacity(t *testing.T) {
	stamp := time.Date(2026, 4, 18, 12, 0, 0, 0, time.UTC)
	day := session.ActivityDay(stamp)
	f := session.ActivityFile{ParentPath: "/parent.jsonl"}
	var buf bytes.Buffer

	smallContent, err := json.Marshal("short prompt")
	require.NoError(t, err)
	smallRec := activityRecord{Type: "message", ID: "m1"}
	smallRec.Message.Role = "user"
	smallRec.Message.Content = activityJSON(smallContent)
	addDashboardMessage(&f, smallRec, stamp, day, day-7, day, &buf)
	require.That(t, len(f.Prompts) == 1 && buf.Cap() > 0 && buf.Cap() <= 1<<20, buf.Cap())

	largePayload := strings.Repeat("a", (1<<20)+1024)
	largeContent, err := json.Marshal(largePayload)
	require.NoError(t, err)
	largeRec := activityRecord{Type: "message", ID: "m2"}
	largeRec.Message.Role = "user"
	largeRec.Message.Content = activityJSON(largeContent)
	addDashboardMessage(&f, largeRec, stamp, day, day-7, day, &buf)
	require.That(t, len(f.Prompts) == 2 && buf.Cap() == 0, "retained oversized compact buffer", buf.Cap())
	var wantBuf bytes.Buffer
	require.NoError(t, json.Compact(&wantBuf, largeContent))
	require.That(t, f.Prompts[1].Content == sha256.Sum256(wantBuf.Bytes()), "oversized content digest changed")
}
