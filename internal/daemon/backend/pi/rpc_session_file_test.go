//go:build unix

package pi

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/require"
)

func freshConfig(t *testing.T) rpc.Config {
	t.Helper()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	file := filepath.Join(agent, "sessions", "reserved.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t.Setenv("MOGU_TEST_CONTEXT", "1")
	bin, err := filepath.Abs("../../../../tests/fake_rpc.py")
	require.NoError(t, err)
	return rpc.Config{Bin: bin, Cwd: root, AgentDir: agent, SessionFile: file}
}

func singleLink(st os.FileInfo) bool {
	return st.Sys().(*syscall.Stat_t).Nlink == 1
}

func TestFreshPiOccupiedReservation(t *testing.T) {
	cfg := freshConfig(t)
	require.NoError(t, os.WriteFile(cfg.SessionFile, nil, 0600))
	before, err := os.Lstat(cfg.SessionFile)
	require.NoError(t, err)
	c, selected, err := rpcStartFresh(t.Context(), cfg, singleLink, func(os.FileInfo) error {
		t.Error("leased an existing file")
		return nil
	})
	if c != nil {
		_, callErr := rpcState(t.Context(), c)
		require.NoError(t, c.Close())
		require.NoError(t, callErr)
	}
	_, wireErr := os.Stat(filepath.Join(cfg.Cwd, "wire.jsonl"))
	require.That(t, errors.Is(wireErr, os.ErrNotExist), "Pi launched", wireErr)
	after, statErr := os.Lstat(cfg.SessionFile)
	require.NoError(t, statErr)
	require.That(t, err != nil && c == nil && selected == nil && os.SameFile(before, after) && after.Size() == 0,
		"adopted foreign empty file", "launched", c != nil, "selected", selected != nil, "same inode", os.SameFile(before, after), "bytes", after.Size(), err)
}

func TestFreshPiLeaseChange(t *testing.T) {
	for _, kind := range []string{"replacement", "hardlink", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			cfg := freshConfig(t)
			file := cfg.SessionFile
			other := file + ".other"
			var leased, retained os.FileInfo
			c, selected, err := rpcStartFresh(t.Context(), cfg, singleLink, func(st os.FileInfo) error {
				leased = st
				if kind == "hardlink" {
					return os.Link(file, other)
				}
				require.NoError(t, os.Rename(file, other))
				if kind == "symlink" {
					require.NoError(t, os.Symlink(other, file))
				} else {
					require.NoError(t, os.WriteFile(file, nil, 0600))
				}
				var err error
				retained, err = os.Lstat(file)
				return err
			})
			if c != nil {
				c.Close()
			}
			require.That(t, c == nil && err != nil && leased != nil && selected != nil && os.SameFile(leased, selected), "wrong launch or lease", err)
			original, err := os.Lstat(other)
			require.NoError(t, err)
			require.That(t, os.SameFile(leased, original) && original.Size() == 0, "lost or wrote original")
			if kind != "hardlink" {
				after, err := os.Lstat(file)
				require.NoError(t, err)
				require.That(t, os.SameFile(retained, after) && retained.Size() == after.Size(), "lost or wrote replacement")
			}
		})
	}
}

func checkStateIdentity(raw []byte, file, expectID string) error {
	var st struct{ SessionID, SessionFile string }
	if err := json.Unmarshal(raw, &st); err != nil {
		return err
	}
	if st.SessionID == "" || st.SessionFile != file || (expectID != "" && st.SessionID != expectID) {
		return errors.New("unexpected Pi session identity")
	}
	return nil
}

func TestFreshPiCreationResume(t *testing.T) {
	cfg := freshConfig(t)
	file := cfg.SessionFile
	var leased os.FileInfo
	c, selected, err := rpcStartFresh(t.Context(), cfg, singleLink, func(st os.FileInfo) error {
		now, err := os.Lstat(file)
		require.NoError(t, err)
		require.That(t, leased == nil && os.SameFile(st, now) && st.Mode().Perm() == 0600 && now.Size() == 0, "expected one private empty lease")
		leased = st
		return nil
	})
	require.NoError(t, err)
	defer c.Close()
	state, err := rpcState(t.Context(), c)
	require.NoError(t, err)
	require.NoError(t, checkStateIdentity(state, file, ""))
	require.NoError(t, c.Close())
	h, err := session.ReadHeader(file, "")
	require.NoError(t, err)
	before, err := os.ReadFile(file)
	require.NoError(t, err)
	require.That(t, leased != nil && selected != nil && os.SameFile(leased, selected), "lease not selected")
	require.NoError(t, checkStateIdentity(state, file, h.ID))
	cfg.ResumeThinking = session.BlankSessionThinking
	resumed, err := rpc.Start(cfg)
	require.NoError(t, err)
	defer resumed.Close()
	state, err = rpcState(t.Context(), resumed)
	require.NoError(t, err)
	require.NoError(t, checkStateIdentity(state, file, h.ID))
	require.NoError(t, resumed.Close())
	current, err := os.Lstat(file)
	require.NoError(t, err)
	after, err := os.ReadFile(file)
	require.NoError(t, err)
	require.That(t, current != nil && os.SameFile(leased, current) && bytes.Equal(before, after), "resume changed native file")
}
