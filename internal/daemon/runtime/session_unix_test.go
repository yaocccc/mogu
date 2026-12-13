//go:build unix

package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func sessionFixture(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	require.NoError(t, os.Mkdir(agent, 0700))
	return agent, filepath.Join(root, "session.jsonl")
}

// This fixture is a real process using native JSONL pipes. It does not load
// Pi, a model, credentials, or the network.
func TestSessionBackendProcess(t *testing.T) {
	mode := os.Getenv("MOGU_SESSION_BACKEND")
	if mode == "" {
		return
	}
	path := ""
	for i, a := range os.Args {
		if a == "--session" && i+1 < len(os.Args) {
			path = os.Args[i+1]
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "ready", "file": path})
	if mode == "orphan" {
		for {
			time.Sleep(time.Hour)
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var c map[string]any
		if json.Unmarshal(scanner.Bytes(), &c) != nil {
			os.Exit(3)
		}
		if c["type"] == "create" {
			if os.WriteFile(path, []byte("latest history"), 0600) != nil {
				os.Exit(4)
			}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "response", "id": c["id"], "success": true, "data": map[string]any{"file": path}})
	}
	if mode == "slow-cleanup" {
		time.Sleep(150 * time.Millisecond)
		_ = os.WriteFile(path+".closed", []byte("flushed"), 0600)
	}
	if mode == "tail-cleanup" {
		// Dispose may emit notifications after the UI stops consuming. The
		// transport must drain them until process exit, not close stdout early.
		for i := 0; i < 512; i++ {
			if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "cleanup", "text": strings.Repeat("x", 8192)}); err != nil {
				os.Exit(7)
			}
		}
		_ = os.WriteFile(path+".closed", []byte("flushed"), 0600)
	}
	os.Exit(0)
}

func sessionClient(t *testing.T, agent, path, mode string) *Client {
	t.Helper()
	t.Setenv("MOGU_SESSION_BACKEND", mode)
	exe, err := os.Executable()
	require.NoError(t, err)
	c, err := Start(Config{Bin: exe, AgentDir: agent, SessionFile: path, Args: []string{"-test.run=^TestSessionBackendProcess$", "--"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	require.That(t, len(c.cmd.ExtraFiles) == 0, "unexpected inherited descriptors")
	select {
	case event := <-c.Events():
		var v struct{ File string }
		require.Thatf(t, json.Unmarshal(event.Data, &v) == nil && v.File == c.SessionFile(), "startup identity: %s", event.Data)
	case <-time.After(5 * time.Second):
		t.Fatal("no backend ready event")
	}
	return c
}

func TestSessionStartOwnsFixedPathAndCloseWaitsForCleanup(t *testing.T) {
	agent, _ := sessionFixture(t)
	c := sessionClient(t, agent, "", "slow-cleanup")
	path := c.SessionFile()
	require.Thatf(t, filepath.IsAbs(path) && strings.HasPrefix(path, agent+string(filepath.Separator)), "new path %q", path)
	if info, err := os.Stat(path); err != nil || info.Size() != 0 || info.Mode().Perm() != 0600 {
		t.Fatal("new session inode was not reserved empty and private before Pi writes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := c.Call(ctx, map[string]any{"type": "create"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(ctx, map[string]any{"type": "switch_session", "sessionPath": "elsewhere"}); err == nil {
		t.Fatal("backend changed its fixed path")
	}
	start := time.Now()
	require.NoError(t, c.Close())
	require.That(t, time.Since(start) >= 100*time.Millisecond, "Close returned before actual shutdown")
	if _, err := os.Stat(path + ".closed"); err != nil {
		t.Fatal("Close returned before writer cleanup")
	}
	if _, err := os.Lstat(filepath.Join(os.Getenv("HOME"), ".config", "mogu", "locks")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("startup created a session lock registry", err)
	}
}

func TestSessionStartFailureReleasesReservation(t *testing.T) {
	agent, path := sessionFixture(t)
	if _, err := Start(Config{Bin: filepath.Join(t.TempDir(), "missing-pi"), AgentDir: agent, SessionFile: path}); err == nil {
		t.Fatal("missing executable accepted")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed exec left its empty reservation")
	}
}

func TestSessionStartRejectsSymlinkAndReplacement(t *testing.T) {
	agent, path := sessionFixture(t)
	original := path + ".history"
	require.NoError(t, os.WriteFile(original, []byte("history"), 0600))
	require.NoError(t, os.Symlink(original, path))
	cfg := Config{Bin: "/bin/false", AgentDir: agent, SessionFile: path}
	if c, err := Start(cfg); err == nil {
		c.Close()
		t.Fatal("accepted a session symlink")
	}
	require.NoError(t, os.Remove(path))
	cfg.ResumeThinking = func(path string) (string, error) {
		require.NoError(t, os.Rename(path, path+".moved"))
		return "", os.WriteFile(path, nil, 0600)
	}
	if c, err := Start(cfg); err == nil {
		c.Close()
		t.Fatal("started Pi on a substituted file")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("failed startup removed a replacement file", err)
	}
	cfg.SessionFile = original
	cfg.ResumeThinking = func(path string) (string, error) {
		return "", os.Rename(path, path+".moved")
	}
	if c, err := Start(cfg); err == nil {
		c.Close()
		t.Fatal("started Pi on vanished history")
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recreated vanished session", err)
	}
	if raw, err := os.ReadFile(original + ".moved"); err != nil || string(raw) != "history" {
		t.Fatal("failed startup modified the moved history")
	}
}

func TestSessionCloseDrainsCleanupOutput(t *testing.T) {
	agent, path := sessionFixture(t)
	c := sessionClient(t, agent, path, "tail-cleanup")
	require.NoError(t, c.Close())
	if _, err := os.Stat(path + ".closed"); err != nil {
		t.Fatal("shutdown output was cut off before cleanup")
	}
}

func TestSessionForcedCloseReportsFailureWithoutBlockingReopen(t *testing.T) {
	agent, path := sessionFixture(t)
	c := sessionClient(t, agent, path, "orphan")
	if err := c.Close(); err == nil || !strings.Contains(err.Error(), "forced") || err != c.Close() {
		t.Fatal("forced shutdown result was lost", err)
	}
	require.NoError(t, sessionClient(t, agent, path, "plain").Close())
}
