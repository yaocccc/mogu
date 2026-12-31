//go:build unix

package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

const retrySession = "sess-retry"

// Leave the assigned group before answering initialize. The real transport
// must time out even after closing stdin. A file gate, not a saved PID, lets
// the child exit; the deadline also bounds its lifetime if the test fails.
func detachedDriver(t *testing.T) (*Driver, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-acp")
	script := `#!/usr/bin/env python3
import json, os, sys, time
os.setpgid(0, os.getpgid(os.getppid()))
for line in sys.stdin:
    msg = json.loads(line)
    method, result = msg["method"], {}
    if method == "initialize" and not os.path.exists("bad-init"):
        caps = {"close": {}}
        if not os.path.exists("no-resume"):
            caps["resume"] = {}
        result = {"protocolVersion": 1, "agentCapabilities": {"sessionCapabilities": caps}}
        if os.path.exists("auth-failed"):
            result["authMethods"] = [{"id": "gemini-api-key"}]
    elif method in ("session/resume", "authenticate"):
        if method == "session/resume":
            with open("resumed", "a") as f: f.write(msg["params"]["sessionId"] + "\n")
        if os.path.exists("auth-failed"):
            code = -32000 if method == "session/resume" else -32001
            print(json.dumps({"jsonrpc":"2.0", "id":msg["id"], "error":{"code":code}}), flush=True)
            continue
        result = {"sessionId": 123 if os.path.exists("invalid-id") else "other-session"}
    elif method == "session/new" and not os.path.exists("bad-new"):
        result = {"sessionId": "sess-retry", "configOptions": [{"id":"model", "currentValue":"a"}]}
    elif method == "session/close":
        with open("trace", "a") as f: f.write(msg["params"]["sessionId"] + "\n")
    print(json.dumps({"jsonrpc":"2.0", "id":msg["id"], "result":result}), flush=True)
for _ in range(1000):
    if not os.path.exists("hold"): break
    time.sleep(0.01)
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hold"), nil, 0o600))
	d, err := New(Config{Bin: bin, Root: t.TempDir()})
	require.NoError(t, err)
	d.closeTimeout = 40 * time.Millisecond
	t.Cleanup(func() { _ = d.Close() })
	return d, dir
}

func reapDetached(t *testing.T, dir string, c *client) {
	t.Helper()
	select {
	case <-c.conn.Reaped():
		t.Fatal("child reaped before gate opened")
	default:
	}
	require.NoError(t, os.Remove(filepath.Join(dir, "hold")))
	select {
	case <-c.conn.Reaped():
	case <-time.After(5 * time.Second):
		t.Fatal("child not reaped")
	}
}

func concurrentCloses(closeFn func() error) []error {
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { errs[i] = closeFn() })
	}
	wg.Wait()
	return errs
}

func TestClientCloseRetryAfterReap(t *testing.T) {
	d, dir := detachedDriver(t)
	c, err := startClient(t.Context(), clientConfig{Bin: d.bin, Dir: dir, CloseTimeout: d.closeTimeout})
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.initialize(t.Context()))
	require.That(t, errors.Is(c.Close(), procutil.ErrCleanup))
	select {
	case _, ok := <-c.Events():
		require.That(t, !ok, "events still open")
	default:
		t.Fatal("client didn't join event pump")
	}
	reapDetached(t, dir, c)
	require.NoError(t, c.Close())
	for _, err := range concurrentCloses(c.Close) {
		require.NoError(t, err)
	}
}

// Observe the real binding under the controller, including failed Open.
type observedDriver struct {
	*Driver
	binding *binding
}

func (d *observedDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Driver.Open(ctx, req)
	if b != nil {
		d.binding = b.(*binding)
	}
	return b, err
}

func TestBindingCloseRetryAndFenceIsolation(t *testing.T) {
	checkCloseRetry(t, false)
}

func TestOpenInitialSettingsFailureRetainsUncleanBinding(t *testing.T) {
	checkCloseRetry(t, true)
}

func checkCloseRetry(t *testing.T, failSettings bool) {
	t.Helper()
	d, dir := detachedDriver(t)
	observed := &observedDriver{Driver: d}
	reg, err := driver.NewRegistry(driver.Instance{ID: "test", Kind: store.Kind, Health: driver.Ready, Driver: observed})
	require.NoError(t, err)
	var ctrl execution.Controller
	req := driver.OpenRequest{CWD: dir, Epoch: 1}
	if failSettings {
		req.InitialThinking = "unsupported"
	}
	s, err := ctrl.Open(t.Context(), reg, "test", req)
	require.That(t, s != nil && observed.binding != nil, "lost binding", err)
	defer s.Close()
	b := observed.binding
	require.That(t, s.Source() == b.Source() && s.Source().Key.ID == retrySession, "lost confirmed cleanup scope", s.Source())
	if failSettings {
		require.That(t, errors.Is(err, driver.ErrSettingsUnconfirmed) && !errors.Is(err, driver.ErrCreateNotWritten), err)
	} else {
		require.NoError(t, err)
		select {
		case ev := <-s.Events():
			require.That(t, ev.Kind == driver.IdentityReady, ev)
		case <-time.After(time.Second):
			t.Fatal("missing IdentityReady")
		}
		err = s.Close()
	}
	checkPending := func(err error) {
		t.Helper()
		require.That(t, errors.Is(err, procutil.ErrCleanup) && !errors.Is(err, driver.ErrUnconfirmedExit), "not reaped", err)
	}
	checkFence := func() {
		t.Helper()
		require.That(t, d.acquireWriter(retrySession) == driver.ErrUnavailable, "storage fence lost")
		trace, err := os.ReadFile(filepath.Join(dir, "trace"))
		require.NoError(t, err)
		require.That(t, string(trace) == retrySession+"\n", "expected one session/close", string(trace))
	}
	checkPending(err)
	select {
	case _, ok := <-b.Events():
		require.That(t, !ok, "binding events still open")
	default:
		t.Fatal("binding didn't join event pump")
	}
	checkFence()
	resume := driver.OpenRequest{CWD: dir, Resume: &b.src.Key, Epoch: 2}
	_, err = ctrl.Open(t.Context(), reg, "test", resume)
	require.That(t, err == driver.ErrBusy, "controller released early", err)
	for _, err := range concurrentCloses(b.Close) {
		checkPending(err)
	}
	checkFence()
	reapDetached(t, dir, b.c)
	err = s.Close()
	require.That(t, err == driver.ErrUnconfirmedExit, "expected exact storage verdict", err)
	checkFence()
	_, err = ctrl.Open(t.Context(), reg, "test", resume)
	require.That(t, err == driver.ErrUnavailable, "controller must release but not storage", err)
	require.That(t, s.Close() == driver.ErrUnconfirmedExit, "joining the session lost its verdict")
	for _, err := range concurrentCloses(b.Close) {
		require.NoError(t, err)
	}
	checkFence()
}

func TestOpenFailureOwnsPartialClient(t *testing.T) {
	for _, mode := range []string{"bad-init", "bad-new"} {
		t.Run(mode, func(t *testing.T) {
			d, dir := detachedDriver(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, mode), nil, 0o600))
			b, err := d.Open(t.Context(), driver.OpenRequest{CWD: dir, Epoch: 1})
			require.That(t, b != nil && errors.Is(err, errProtocol) && errors.Is(err, procutil.ErrCleanup), "lost partial client", err)
			require.That(t, errors.Is(err, driver.ErrCreateNotWritten) == (mode == "bad-init"), err)
			reapDetached(t, dir, b.(*binding).c)
			verdict := b.Close()
			if mode == "bad-init" {
				require.NoError(t, verdict) // initialization never attempted creation
			} else {
				require.That(t, verdict == driver.ErrUnconfirmedExit, "lost ambiguous creation verdict", verdict)
			}
			_, err = os.Stat(filepath.Join(dir, "trace"))
			require.That(t, os.IsNotExist(err), "closed an unverified session", err)
		})
	}
}

func TestResumeCleanupBeforeAndAfterNativeWrite(t *testing.T) {
	for _, mode := range []string{"bad-init", "no-resume", "wrong-resume", "invalid-id", "auth-failed"} {
		t.Run(mode, func(t *testing.T) {
			d, dir := detachedDriver(t)
			sent := mode != "bad-init" && mode != "no-resume"
			if mode == "auth-failed" {
				t.Setenv("GEMINI_API_KEY", "fixture")
			}
			// A second driver sharing the same store creates a real fixture DB.
			bin, err := filepath.Abs("../../../../tests/fake_agy_acp.py")
			require.NoError(t, err)
			peer, err := New(Config{Bin: bin, Root: d.store.Scope().Root()})
			require.NoError(t, err)
			defer peer.Close()
			ctx := t.Context()
			seed, err := peer.Open(ctx, driver.OpenRequest{CWD: dir, Epoch: 1})
			require.NoError(t, err)
			key := seed.Source().Key
			require.NoError(t, seed.Close())

			require.NoError(t, os.WriteFile(filepath.Join(dir, mode), nil, 0o600))
			req := driver.OpenRequest{CWD: dir, Resume: &key, Epoch: 2}
			b, err := d.Open(ctx, req)
			if b != nil {
				defer func() {
					_ = os.Remove(filepath.Join(dir, "hold"))
					_ = b.Close()
				}()
			}
			require.That(t, b != nil && errors.Is(err, procutil.ErrCleanup) && b.Source().Key.ID == "", "lost partial resume", err)
			_, err = peer.Open(ctx, req)
			if sent {
				require.That(t, err == driver.ErrUnavailable, "lost storage fence before reap", err)
			} else {
				require.That(t, err == driver.ErrBusy, "lost reservation before reap", err)
			}
			reapDetached(t, dir, b.(*binding).c)
			verdict := b.Close()
			trace, err := os.ReadFile(filepath.Join(dir, "resumed"))
			if sent {
				require.That(t, err == nil && string(trace) == key.ID+"\n" && verdict == driver.ErrUnconfirmedExit, err, verdict)
				_, err = peer.Open(ctx, req)
				require.That(t, errors.Is(err, driver.ErrUnavailable), "lost storage fence after ambiguous resume", err)
				return
			}
			require.That(t, os.IsNotExist(err), "unexpected resume", string(trace))
			require.NoError(t, verdict)
			replacement, err := peer.Open(ctx, req)
			require.NoError(t, err)
			defer replacement.Close()
			require.NoError(t, b.Close())
			require.That(t, replacement.Source().Key == key && d.acquireWriter(key.ID) == driver.ErrBusy, "old cleanup released replacement")
		})
	}
}

func TestBindingCloseIdempotentDoesNotDeleteReplacementWriter(t *testing.T) {
	d, err := New(Config{Root: t.TempDir()})
	require.NoError(t, err)
	defer d.Close()
	require.NoError(t, d.acquireWriter(retrySession))
	key, err := d.store.Scope().Key(retrySession)
	require.NoError(t, err)
	b := newBinding(d, newQueueClient(32), driver.Source{Key: key, Epoch: 1}, retrySession)
	b.start("")
	require.NoError(t, b.Close())
	require.NoError(t, d.acquireWriter(retrySession))
	defer d.releaseWriter(retrySession)
	for _, err := range concurrentCloses(b.Close) {
		require.NoError(t, err)
	}
	require.That(t, d.acquireWriter(retrySession) == driver.ErrBusy, "old close deleted replacement writer")
}
