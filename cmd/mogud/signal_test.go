//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestSignalHelper(t *testing.T) {
	if os.Getenv("MOGU_DAEMON_TEST_PROCESS") != "yes" {
		return
	}
	os.Args = []string{"mogud", "--listen", "127.0.0.1:0"}
	main()
}
func TestSIGTERMReclaimsWriterBeforeExit(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOGU_DAEMON_TEST_PROCESS", "yes")
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "agent"))
	t.Setenv("PI_BIN", bin)
	t.Setenv("MOGU_TEST_DIR", home)
	t.Setenv(proto.EnvStateDir, state)
	t.Setenv(proto.EnvToken, "")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestSignalHelper$")
	cmd.Dir = home
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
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
	c, _, err := websocket.Dial(ctx, "ws://localhost/ws", &websocket.DialOptions{HTTPClient: socketClient(e.Socket), HTTPHeader: map[string][]string{"Authorization": {"Bearer " + e.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err = c.Write(ctx, websocket.MessageText, []byte(`{"id":1,"method":"session.new"}`)); err != nil {
		t.Fatal(err)
	}
	var opened proto.SessionOpened
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var reply proto.Frame
		if err = json.Unmarshal(b, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.ID != 1 {
			continue
		}
		if reply.Error != nil {
			t.Fatal(reply.Error)
		}
		if err = json.Unmarshal(reply.Result, &opened); err != nil {
			t.Fatal(err)
		}
		break
	}
	pid, err := strconv.Atoi(opened.Session.NativeID)
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatalf("writer %d survived SIGTERM", pid)
	}
	if _, err = os.Stat(filepath.Join(state, proto.EndpointFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("daemon discovery not withdrawn")
	}
}
