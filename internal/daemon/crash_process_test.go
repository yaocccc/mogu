//go:build linux

package daemon_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"golang.org/x/sys/unix"
)

func crashFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, data, mode))
}
func preflightCrash(t *testing.T) {
	t.Helper()
	fd, err := unix.PidfdOpen(os.Getpid(), 0)
	require.NoError(t, err)
	defer unix.Close(fd)
	require.NoError(t, unix.PidfdSendSignal(fd, 0, nil, 0))
	require.That(t, sameFile("/proc/self/exe", "/proc/self/exe"), "missing procfs")
}
func sameFile(a, b string) bool {
	x, e := os.Stat(a)
	y, f := os.Stat(b)
	return e == nil && f == nil && os.SameFile(x, y)
}

const crashSubmitID = "crash"

// Use the controller path for the independent Pi writer. Only the unwrapped
// *pi.Driver registers the daemon's direct Pi store in an injected registry.
type crashControllerPi struct {
	*pi.Driver
	hit        func(string)
	beforeBind func(driver.NativeKey)
}

func (d *crashControllerPi) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	if r.Resume == nil {
		d.hit("creation_reserved")
	}
	return d.Driver.Open(ctx, r)
}

func (d *crashControllerPi) CreatedLease(k driver.NativeKey, cwd, path string) (string, error) {
	tag, err := d.Driver.CreatedLease(k, cwd, path)
	if err == nil {
		d.hit("identity_before_bind")
		if d.beforeBind != nil {
			d.beforeBind(k)
		}
	}
	return tag, err
}

// This is the actual daemon.New + WS serving loop in a separate address space.
// No debug method, failpoint environment variable or kill path exists in mogud.
func TestCrashMatrixDaemon(t *testing.T) {
	if os.Getenv("CRASH_MATRIX_HELPER") != "1" {
		return
	}
	root := os.Getenv("MOGU_TEST_DIR")
	home := filepath.Join(root, "home")
	agent := filepath.Join(root, "agent")
	state := filepath.Join(root, "state")
	parent := strconv.Itoa(os.Getppid())
	sameOwner := func() bool {
		return parent == os.Getenv("CRASH_PARENT") && strconv.Itoa(os.Getppid()) == parent && sameFile("/proc/self/cwd", root) && sameFile("/proc/self/exe", "/proc/"+parent+"/exe")
	}
	require.That(t, filepath.Dir(root) == "/tmp" && strings.HasPrefix(filepath.Base(root), "mogu-e2e.crash-") && os.Getenv("HOME") == home && os.Getenv("PI_CODING_AGENT_DIR") == agent && os.Getenv("MOGU_STATE_DIR") == state && sameOwner(), "not an owned crash fixture")
	real, e := filepath.EvalSymlinks(root)
	require.That(t, e == nil && real == root, "unsafe root")
	st, e := os.Stat(root)
	require.That(t, e == nil && st.Mode().Perm() == 0700 && int(st.Sys().(*syscall.Stat_t).Uid) == os.Getuid(), "unsafe fixture ownership")
	// Pin self, not a PID obtained from a daemon.json, process list or journal.
	fd, e := unix.PidfdOpen(os.Getpid(), 0)
	require.NoError(t, e)
	defer unix.Close(fd)
	require.NoError(t, unix.PidfdSendSignal(fd, 0, nil, 0))
	src := drivertest.New(drivertest.Config{Namespace: "source", Models: []driver.Model{{Provider: "local", ID: "A"}}, ContextBytes: 65536, PublicHistory: []string{"known source task"}})
	src.Seed("stable", root, "u", []driver.Record{{ID: "u", Role: "user", Text: "known source task"}})
	bin := filepath.Join(root, "pi")
	pd, e := pi.New(pi.Config{Bin: bin, AgentDir: agent})
	require.NoError(t, e)
	point := os.Getenv("CRASH_POINT")
	hit := func(p string) {
		if point == p {
			if e := os.WriteFile(filepath.Join(root, "reached"), []byte(p), 0600); e != nil {
				panic(e)
			}
			select {}
		}
	}
	target := driver.Instance{ID: "pi", Kind: "pi", Health: driver.Ready, Driver: pd}
	controller := &crashControllerPi{Driver: pd, hit: hit}
	if os.Getenv("CRASH_CONTROLLER") == "true" {
		target.Driver = controller
	}
	reg, e := driver.NewRegistry(driver.Instance{ID: "source", Kind: "fake", Health: driver.Ready, Driver: src}, target)
	require.NoError(t, e)
	cfg := daemon.Config{Token: "secret", Cwd: root, AgentDir: agent, StateDir: state, Pi: bin, Backends: reg, NoPlanUsage: true}
	s, e := daemon.New(cfg)
	require.NoError(t, e)
	daemon.InstallCrashBarrier(s, hit)
	if point == "bound" {
		controller.beforeBind = func(k driver.NativeKey) {
			daemon.HoldCrashRedirect(s, crashSubmitID, k, func() { hit("bound") })
		}
	}
	srv := httptest.NewServer(s.LocalHandler())
	crashFile(t, filepath.Join(root, "address-"+point), []byte("ws"+strings.TrimPrefix(srv.URL, "http")+proto.WSPath), 0600)
	command, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch command {
	case "crash\n":
		marker, e := os.ReadFile(filepath.Join(root, "reached"))
		require.That(t, e == nil && string(marker) == point && sameOwner(), "refusing unverified crash")
		require.NoError(t, unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0))
		panic("survived SIGKILL")
	case "stop\n":
		if e := s.Close(); e != nil {
			t.Error(e)
		}
		srv.Close()
	default:
		os.Exit(2) // parent gone/test failed: close all pipes, including synthetic Pi's stdin.
	}
}

type crashProcess struct {
	done chan struct{}
	pipe io.WriteCloser
	err  error
	log  string
}

func startCrashProcess(t *testing.T, root, point string, controller bool) (*crashProcess, *wire) {
	t.Helper()
	bin, e := os.Executable()
	require.NoError(t, e)
	cmd := exec.Command(bin, "-test.run=^TestCrashMatrixDaemon$")
	cmd.Dir = root
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + root + "/home", "XDG_CONFIG_HOME=" + root + "/home/config", "XDG_DATA_HOME=" + root + "/home/data", "XDG_CACHE_HOME=" + root + "/home/cache", "XDG_STATE_HOME=" + root + "/home/state", "XDG_RUNTIME_DIR=" + root + "/run", "MOGU_TEST_DIR=" + root, "PI_CODING_AGENT_DIR=" + root + "/agent", "MOGU_STATE_DIR=" + root + "/state", "CODEX_HOME=" + root + "/codex", "TMPDIR=" + root + "/tmp", "CRASH_MATRIX_HELPER=1", "CRASH_POINT=" + point, "CRASH_CONTROLLER=" + strconv.FormatBool(controller), fmt.Sprintf("CRASH_PARENT=%d", os.Getpid()), "GORACE=atexit_sleep_ms=0"}
	p := &crashProcess{done: make(chan struct{}), log: filepath.Join(root, "daemon-"+point+".log")}
	log, e := os.OpenFile(p.log, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, e)
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	p.pipe, e = cmd.StdinPipe()
	require.NoError(t, e)
	require.NoError(t, cmd.Start())
	go func() { p.err = cmd.Wait(); close(p.done) }()
	t.Cleanup(func() { p.pipe.Close(); p.wait(t) })
	var url string
	waitFor(t, 8*time.Second, "crash helper address", func() bool {
		select {
		case <-p.done:
			b, _ := os.ReadFile(p.log)
			t.Fatalf("helper exited: %s", b)
		default:
		}
		b, _ := os.ReadFile(filepath.Join(root, "address-"+point))
		url = string(b)
		return strings.HasSuffix(url, proto.WSPath)
	})
	w := fixture{url: url}.connect(t)
	w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	return p, w
}
func (p *crashProcess) wait(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(12 * time.Second):
		t.Fatal("sandbox helper exit timeout")
	}
}
func (p *crashProcess) stop(t *testing.T, crash bool) {
	t.Helper()
	v := "stop\n"
	if crash {
		v = "crash\n"
	}
	_, e := io.WriteString(p.pipe, v)
	require.NoError(t, e)
	p.wait(t)
	if crash {
		e, ok := p.err.(*exec.ExitError)
		if ok && e.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL {
			return
		}
	} else if p.err == nil {
		return
	}
	b, _ := os.ReadFile(p.log)
	t.Fatalf("unexpected helper outcome: %v %s", p.err, b)
}

// Reconnect with the client creationId, not the private native path or the
// handle from the dead daemon. A durable header alone is not a create reply.
func TestMultiBackendCreationCrashReplay(t *testing.T) {
	root := crashRoot(t)
	const point = "created_before_identity"
	p, w := startCrashProcess(t, root, point, false)
	route := crashPiRoute(t, w, root)
	const id = "client-first-create"
	params := map[string]string{"creationId": id, "cwd": root, "routeId": route}
	w.send("session.new", params)
	waitFor(t, 8*time.Second, "native create before RPC identity", func() bool { b, _ := os.ReadFile(filepath.Join(root, "reached")); return string(b) == point })
	p.stop(t, true)
	_ = w.c.CloseNow()
	waitFor(t, 5*time.Second, "native pipe exit", func() bool { return journal(t, root).exits == 1 })
	orig := journal(t, root)
	require.That(t, orig.native != "" && orig.creates == 1 && orig.effects == 0, orig)
	q, ws := startCrashProcess(t, root, "recovery", false)
	var status, again proto.OperationStatus
	ref := proto.OperationRef{OperationID: id}
	ws.call("operations.get", ref, &status)
	require.That(t, status.OperationID == id && status.LogicalID != "" && status.State == "create_unknown", status)
	ws.fails(proto.CodeUnavailable, "session.new", params)
	ws.call("operations.get", ref, &again)
	require.That(t, again == status, again, status)
	_ = ws.c.CloseNow()
	q.stop(t, false)
	end := journal(t, root)
	require.That(t, end == orig, end, orig)
	idx, e := catalog.Open(filepath.Join(root, "state"))
	require.NoError(t, e)
	defer idx.Close()
	intents, e := idx.PendingCreates(t.Context())
	require.That(t, e == nil && len(intents) == 1 && intents[0].OperationID == id && intents[0].LogicalID == status.LogicalID, intents, e)
	ms, e := idx.Members(t.Context(), status.LogicalID)
	require.That(t, e == nil && len(ms) == 0, "guessed native ownership", ms, e)
}
