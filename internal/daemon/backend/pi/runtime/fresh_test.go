//go:build unix

package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestFreshSessionCollision(t *testing.T) {
	for _, kind := range []string{"empty", "history", "hardlink", "symlink", "parent-alias"} {
		t.Run(kind, func(t *testing.T) {
			agent, path := sessionFixture(t)
			other := path + ".other"
			var want string
			switch kind {
			case "empty":
				require.NoError(t, os.WriteFile(path, nil, 0600))
			case "history":
				want = "foreign history"
				require.NoError(t, os.WriteFile(path, []byte(want), 0600))
			case "hardlink", "symlink":
				require.NoError(t, os.WriteFile(other, nil, 0600))
				if kind == "hardlink" {
					require.NoError(t, os.Link(other, path))
				} else {
					require.NoError(t, os.Symlink(other, path))
				}
			case "parent-alias":
				require.NoError(t, os.Symlink(agent, other))
				path = filepath.Join(other, "new.jsonl")
			}
			before, err := os.Lstat(path)
			if kind == "parent-alias" {
				require.That(t, errors.Is(err, os.ErrNotExist), err)
			} else {
				require.NoError(t, err)
			}
			called := false
			c, err := Start(Config{Bin: "/bin/false", AgentDir: agent, SessionFile: path, CreateSession: func(os.FileInfo) error {
				called = true
				return nil
			}})
			if c != nil {
				c.Close()
			}
			after, statErr := os.Lstat(path)
			if before == nil {
				require.That(t, errors.Is(statErr, os.ErrNotExist), "created through parent alias", statErr)
			} else {
				raw, readErr := os.ReadFile(path)
				require.That(t, statErr == nil && readErr == nil && os.SameFile(before, after) && string(raw) == want, "changed foreign file", statErr, readErr)
			}
			require.That(t, err != nil && c == nil && !called, "accepted collision before launch", called, err)
		})
	}
}

func TestFreshSessionRejectedLeaseCleanup(t *testing.T) {
	agent, path := sessionFixture(t)
	rejected := errors.New("lease rejected")
	var selected os.FileInfo
	c, err := Start(Config{Bin: "/bin/false", AgentDir: agent, SessionFile: path, CreateSession: func(st os.FileInfo) error {
		selected = st
		return rejected
	}})
	if c != nil {
		c.Close()
	}
	_, statErr := os.Lstat(path)
	require.That(t, selected != nil && c == nil && errors.Is(err, rejected) && errors.Is(statErr, os.ErrNotExist), "failed lease left an empty file or launched Pi", err, statErr)
}
