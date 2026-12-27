//go:build linux

package procutil

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRunGroupExitAndCancel(t *testing.T) {
	for _, race := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", "-c", "exit 7")
		started := make(chan struct{})
		observe := func(pid, flags int) error {
			err := waitLeader(pid, flags)
			if race && flags == 0 {
				// Let the exec watcher win cleanup with an exited leader.
				cancel()
				select {
				case <-started:
				case <-time.After(3 * time.Second):
					t.Error("Cancel did not start cleanup")
				}
			}
			return err
		}
		calls := 0
		kill := func(cmd *exec.Cmd) error {
			calls++
			if calls == 1 {
				close(started)
			}
			// Never actually signal if the ordering under test regresses.
			if err := waitLeader(cmd.Process.Pid, unix.WNOHANG); err != nil {
				t.Errorf("leader already reaped at signal: %v", err)
				return ErrCleanup
			}
			return nil
		}
		err := runGroup(cmd, time.Second, observe, kill)
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 7 {
			t.Fatalf("lost exit error: %v", err)
		}
		_ = cmd.Cancel() // Even a late callback must not signal the old PGID.
		if calls != 1 {
			t.Fatalf("cleanup calls: %d", calls)
		}
	}
}

func TestRunGroupCleanupUncertain(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		observeErr   error
		wantKills    int
	}{
		{"lost child", "exit 0", unix.ECHILD, 0},
		{"observer failure", "exec sleep 10", unix.EMFILE, 1},
		{"signal failure", "exit 1", nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "sh", "-c", tc.script)
			observe := func(pid, flags int) error {
				if tc.observeErr != nil {
					return tc.observeErr
				}
				return waitLeader(pid, flags)
			}
			calls := 0
			kill := func(cmd *exec.Cmd) error {
				calls++
				if tc.observeErr == nil {
					return ErrCleanup
				}
				return KillGroup(cmd)
			}
			err := runGroup(cmd, time.Second, observe, kill)
			_ = cmd.Cancel()
			if !errors.Is(err, ErrCleanup) || calls != tc.wantKills || cmd.ProcessState == nil {
				t.Fatalf("err=%v signals=%d state=%v", err, calls, cmd.ProcessState)
			}
			var exit *exec.ExitError
			if tc.wantKills != 0 && !errors.As(err, &exit) {
				t.Fatalf("missing exit error: %v", err)
			}
		})
	}
}
