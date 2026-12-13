//go:build unix

package runtime

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func processLive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
		return false
	} else if err != nil && err != syscall.EPERM {
		return true // An inspection failure is not evidence of process exit.
	}
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		if end := strings.LastIndex(string(raw), ") "); end >= 0 && strings.HasPrefix(string(raw)[end+2:], "Z ") {
			return false
		}
	}
	return true
}
func processBirth(pid int) string {
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		if end := strings.LastIndex(string(raw), ") "); end >= 0 {
			fields := strings.Fields(string(raw)[end+2:])
			if len(fields) > 19 {
				boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
				return "proc:" + strings.TrimSpace(string(boot)) + ":" + fields[19]
			}
		}
	}
	raw, err := exec.Command("/bin/ps", "-p", strconv.Itoa(pid), "-o", "lstart=").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
func sameProcess(pid int, birth string) bool {
	if !processLive(pid) {
		return false
	}
	current := processBirth(pid)
	return birth == "" || current == "" || current == birth
}

// Capture before closing stdin: a wrapper may otherwise exit and reparent its
// Pi/tools. PID birth identities keep cleanup from targeting recycled PIDs,
// including the launcher's own: once it is reaped, its PID can name an
// unrelated process whose children must never become cleanup targets.
func captureDescendants(pid int, birth string) (map[int]string, error) {
	raw, err := exec.Command("/bin/ps", "-eo", "pid=,ppid=").Output()
	if err != nil {
		return nil, fmt.Errorf("inspect Pi descendants: %w", err)
	}
	// Verified after the snapshot, so the tree read above was this launcher's.
	current := processBirth(pid)
	if !processLive(pid) {
		return nil, errLauncherExited
	}
	if birth == "" || current != birth {
		return nil, errors.New("Pi launcher identity could not be verified; its descendants were not signalled")
	}
	parents := map[int]int{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		var p, pp int
		if _, e := fmt.Sscan(line, &p, &pp); e == nil {
			parents[p] = pp
		}
	}
	out := map[int]string{}
	for child := range parents {
		seen := map[int]bool{}
		for p := child; p > 1 && !seen[p]; p = parents[p] {
			seen[p] = true
			if parents[p] == pid {
				out[child] = processBirth(child)
				break
			}
		}
	}
	return out, nil
}
func finishDescendants(children map[int]string) error {
	for pid, birth := range children {
		if sameProcess(pid, birth) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	deadline := time.Now().Add(time.Second)
	for {
		alive := 0
		for pid, birth := range children {
			if sameProcess(pid, birth) {
				alive = pid
				break
			}
		}
		if alive == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Pi descendant %d did not exit", alive)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
