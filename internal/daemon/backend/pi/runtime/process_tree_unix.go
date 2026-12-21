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
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		stat := string(raw)
		if end := strings.LastIndex(stat, ") "); end >= 0 {
			state := stat[end+2:]
			if strings.HasPrefix(state, "Z ") || strings.HasPrefix(state, "X ") {
				return false
			}
		}
	}
	// Reaping can remove stat during the read. Check presence last because
	// a procfs failure alone does not establish exit.
	return syscall.Kill(pid, 0) != syscall.ESRCH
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
	return birth != "" && processLive(pid) && processBirth(pid) == birth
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
	children := map[int][]int{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		child, e1 := strconv.Atoi(fields[0])
		parent, e2 := strconv.Atoi(fields[1])
		if e1 == nil && e2 == nil && child > 1 && child != pid {
			children[parent] = append(children[parent], child)
		}
	}
	out := map[int]string{}
	for queue := children[pid]; len(queue) > 0; {
		child := queue[0]
		queue = queue[1:]
		if _, seen := out[child]; !seen {
			out[child] = processBirth(child)
			queue = append(queue, children[child]...)
		}
	}
	return out, nil
}

// Open the handle before verifying identity so systems with pidfd support
// keep the signal bound to that process even if the PID is reused.
func stopDescendant(pid int, birth string) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer p.Release()
	if !sameProcess(pid, birth) {
		if processLive(pid) {
			return errors.New("identity could not be verified")
		}
		return nil
	}
	return p.Kill()
}

func finishDescendants(children map[int]string) error {
	var cleanupErr error
	for pid, birth := range children {
		if err := stopDescendant(pid, birth); err != nil && !errors.Is(err, os.ErrProcessDone) {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("Pi descendant %d cleanup unconfirmed: %w", pid, err))
			delete(children, pid)
		}
	}
	deadline := time.Now().Add(time.Second)
	for {
		alive := 0
		for pid := range children {
			if processLive(pid) {
				alive = pid
				break
			}
		}
		if alive == 0 {
			return cleanupErr
		}
		if time.Now().After(deadline) {
			return errors.Join(cleanupErr, fmt.Errorf("Pi descendant %d did not exit", alive))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
