//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type foreignDirectory struct{ os.FileInfo }

func (s foreignDirectory) Sys() any {
	stat := *s.FileInfo.Sys().(*syscall.Stat_t)
	stat.Uid++
	return &stat
}

func TestPrivateStateDirectoryOwner(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	st, err := os.Lstat(dir)
	require.NoError(t, err)
	require.That(t, privateStateDir(st) && !privateStateDir(foreignDirectory{st}), "directory ownership was ignored")
}

func TestSignalHelper(t *testing.T) {
	switch os.Getenv("MOGU_DAEMON_TEST_PROCESS") {
	case "yes":
		os.Args = []string{"mogud", "--listen", "127.0.0.1:0"}
	case "init":
		os.Args = []string{"mogud", "init"}
	default:
		return
	}
	main()
}

func TestInitInterruptAtPrompt(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			home := t.TempDir()
			state := filepath.Join(home, "state")
			t.Setenv("HOME", home)
			t.Setenv(proto.EnvStateDir, state)
			t.Setenv("MOGU_DAEMON_TEST_PROCESS", "init")
			exe, err := os.Executable()
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestSignalHelper$")
			in, err := cmd.StdinPipe()
			require.NoError(t, err)
			defer in.Close()
			out, err := cmd.StderrPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			_, err = bufio.NewReader(out).ReadString(':')
			require.NoError(t, err)
			require.NoError(t, cmd.Process.Signal(sig))
			err = cmd.Wait()
			require.That(t, ctx.Err() == nil && err != nil && cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() == sig, "init did not exit on signal", sig, err)
			initAssertMissing(t, state)
		})
	}
}
func TestSIGTERMReclaimsWriterBeforeExit(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	t.Setenv("MOGU_DAEMON_TEST_PROCESS", "yes")
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	agent := filepath.Join(home, "agent")
	require.NoError(t, os.Mkdir(agent, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(agent, "models.json"), []byte(`{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}`), 0600))
	require.NoError(t, os.Mkdir(state, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), []byte(`{"backends":[{"id":"pi","driver":"pi","enabled":true}]}`), 0600))
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t.Setenv("PI_BIN", bin)
	t.Setenv("MOGU_TEST_DIR", home)
	t.Setenv(proto.EnvStateDir, state)
	t.Setenv(proto.EnvToken, "")
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestSignalHelper$")
	cmd.Dir = home
	err = cmd.Start()
	require.That(t, err == nil, err)
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Signal(syscall.SIGTERM)
			cmd.Wait()
		}
	}()
	var e proto.Endpoint
	for {
		e, err = endpoint.Read(state)
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("test daemon did not start")
		case <-time.After(5 * time.Millisecond):
		}
	}
	c, err := client.DialLocal(ctx, e.URL, e.Token, e.Socket)
	require.NoError(t, err)
	defer c.Close()
	var models proto.ModelsPreviewResult
	require.NoError(t, c.Call(ctx, "models.preview", proto.ModelsPreviewParams{Cwd: home}, &models))
	require.That(t, len(models.Routes) == 1 && models.Routes[0].Available && models.Routes[0].RouteID != "", "missing Pi route")
	var opened proto.SessionOpened
	require.NoError(t, c.Call(ctx, "session.new", proto.SessionNewParams{
		CreationID: "signal-writer", RouteID: models.Routes[0].RouteID, Cwd: home,
	}, &opened))
	pid, err := strconv.Atoi(opened.Session.NativeID)
	require.NoError(t, err)
	require.That(t, pid > 0 && pid != cmd.Process.Pid, "invalid writer PID", pid)
	require.NoError(t, syscall.Kill(pid, 0))
	err = cmd.Process.Signal(syscall.SIGTERM)
	require.That(t, err == nil, err)
	err = cmd.Wait()
	require.That(t, err == nil, err)
	require.Thatf(t, errors.Is(syscall.Kill(pid, 0), syscall.ESRCH), "writer %d survived SIGTERM", pid)
	_, err = os.Stat(filepath.Join(state, proto.EndpointFile))
	require.That(t, errors.Is(err, os.ErrNotExist), "daemon discovery not withdrawn")
}
