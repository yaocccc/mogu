//go:build linux

package runtime

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A subreaper is process-wide. Give each writer its own so it can never
// adopt or signal another binding's tools. No Pi traffic passes through it.
const reaperName = "mogud-pi-reaper"

func startPiCommand(cmd *exec.Cmd, writer bool) (*writerGuard, error) {
	if !writer {
		return nil, cmd.Start()
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	control := os.NewFile(uintptr(fds[0]), "writer lifetime")
	child := os.NewFile(uintptr(fds[1]), "parent lifetime")
	cmd.ExtraFiles = []*os.File{child}
	cmd.Path = "/proc/self/exe"
	cmd.Args = append([]string{reaperName}, cmd.Args...)
	err = cmd.Start()
	cmd.ExtraFiles = nil
	child.Close()
	if err != nil {
		control.Close()
		return nil, err
	}
	// Retain synchronous exec failure reporting, including for a new
	// session whose empty file must be removed on failed startup.
	var ready [4]byte
	_ = control.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err = io.ReadFull(control, ready[:]); err != nil {
		control.Close()
		killProcessGroup(cmd) // The child is still unreaped at this point.
		_ = cmd.Wait()
		return nil, errors.New("could not start the supervised Pi writer")
	}
	return &writerGuard{control, int(binary.LittleEndian.Uint32(ready[:]))}, nil
}

func init() {
	if len(os.Args) > 1 && os.Args[0] == reaperName {
		os.Exit(superviseWriter(os.Args[1:]))
	}
}

func superviseWriter(args []string) int {
	const failed = 125
	// Only a re-exec of this daemon can supervise a writer. Descriptor 3
	// stays private to those two processes.
	parent, err := os.Stat("/proc/" + strconv.Itoa(os.Getppid()) + "/exe")
	self, selfErr := os.Stat("/proc/self/exe")
	if err != nil || selfErr != nil || !os.SameFile(self, parent) || unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) != nil {
		return failed
	}
	unix.CloseOnExec(3)
	control := os.NewFile(3, "parent lifetime")
	changed := make(chan os.Signal, 1)
	signal.Notify(changed, syscall.SIGCHLD)
	pi, err := os.StartProcess(args[0], args, &os.ProcAttr{
		Env:   childEnvironment(""), // The extension marker names Pi's immediate parent.
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		Sys:   &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL},
	})
	if err != nil {
		return failed
	}
	os.Stdin.Close()
	os.Stdout.Close()
	os.Stderr.Close()
	stop := make(chan struct{})
	var ready [4]byte
	binary.LittleEndian.PutUint32(ready[:], uint32(pi.Pid))
	if _, err := control.Write(ready[:]); err != nil {
		close(stop)
	} else {
		go func() {
			if n, _ := control.Read(ready[:1]); n == 0 {
				// The daemon exited. Pi also sees stdin EOF and gets the
				// same time to flush as on an ordinary close.
				time.Sleep(writerExitGrace)
			}
			close(stop)
		}()
	}

	// A single waiter also reaps orphans that exit during a long session.
	// After the writer exits, each newly orphaned child is adopted here,
	// regardless of its session or process group. Only ECHILD proves exit.
	var exit int
	var deadline time.Time
	for {
		var status unix.WaitStatus
		pid, err := unix.Wait4(-1, &status, unix.WNOHANG|unix.WALL, nil)
		switch {
		case err == unix.EINTR:
		case err == unix.ECHILD && !deadline.IsZero():
			return exit
		case err != nil:
			return failed
		case pid == pi.Pid && deadline.IsZero():
			exit = status.ExitStatus()
			deadline = time.Now().Add(time.Second)
		case pid > 0:
		case !deadline.IsZero():
			if time.Now().After(deadline) {
				return failed
			}
			killAdopted()
			time.Sleep(5 * time.Millisecond)
		default:
			select {
			case <-changed:
			case <-stop:
				// Still unreaped, so the writer's group ID cannot be reused.
				_ = unix.Kill(-pi.Pid, unix.SIGKILL)
				_ = pi.Kill()
				stop = nil
			}
		}
	}
}

func killAdopted() {
	// The sole waiter is here. A listed child keeps its PID until reaped.
	files, _ := filepath.Glob("/proc/self/task/*/children")
	for _, path := range files {
		data, _ := os.ReadFile(path)
		for field := range strings.FieldsSeq(string(data)) {
			if pid, err := strconv.Atoi(field); err == nil && pid > 1 {
				_ = unix.Kill(pid, unix.SIGKILL)
			}
		}
	}
}
