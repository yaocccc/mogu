//go:build unix

package codex

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

func detachedCodexDriver(t *testing.T, resumeMode string) (*Driver, string, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "codex")
	cwd := filepath.Join(root, "work")
	require.NoError(t, os.Mkdir(home, 0o700))
	require.NoError(t, os.Mkdir(cwd, 0o700))
	bin := filepath.Join(root, "fake-codex")
	script := `#!/usr/bin/env python3
import json, os, sys, time
os.setpgid(0, os.getpgid(os.getppid()))
home = os.environ["CODEX_HOME"]
cwd = os.getcwd()
mode = os.environ.get("RESUME_MODE", "")
target = {
    "id": "thread-target",
    "sessionId": "session-target",
    "cwd": cwd,
    "source": "appServer",
    "ephemeral": False,
    "status": {"type": "idle"},
    "turns": [],
}
for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialized":
        continue
    req_id = msg["id"]
    if method == "initialize":
        resp = {"id": req_id, "result": {"userAgent": "codex-test", "codexHome": home}}
    elif method == "thread/list":
        resp = {"id": req_id, "result": {"data": [target], "nextCursor": None}}
    elif method == "thread/read":
        resp = {"id": req_id, "result": {"thread": target}}
    elif method == "thread/resume":
        if mode == "resume_error":
            resp = {"id": req_id, "error": {"code": -32000, "message": "resume failed"}}
        else:
            thread = dict(target)
            if mode == "mismatch_id":
                thread["id"] = "thread-wrong"
            elif mode == "mismatch_session":
                thread["sessionId"] = "session-wrong"
            elif mode == "bad_history":
                thread["turns"] = None
            resp = {"id": req_id, "result": {"thread": thread, "cwd": cwd, "model": "codex-fixture"}}
    else:
        resp = {"id": req_id, "error": {"code": -32601, "message": "unknown"}}
    print(json.dumps(resp), flush=True)
for _ in range(1000):
    if not os.path.exists(os.path.join(cwd, "hold")):
        break
    time.sleep(0.01)
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "hold"), nil, 0o600))
	t.Setenv("RESUME_MODE", resumeMode)
	d, err := New(Config{Bin: bin, Home: home})
	require.NoError(t, err)
	d.closeTimeout = 40 * time.Millisecond
	return d, cwd, filepath.Join(cwd, "hold")
}

func releaseDetachedCodex(t *testing.T, hold string, closeBinding func() error) {
	t.Helper()
	require.NoError(t, os.Remove(hold))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := closeBinding(); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("failed to close detached codex process after releasing hold")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFailedResumeEndsEventsWithoutPump(t *testing.T) {
	d, cwd, hold := detachedCodexDriver(t, "resume_error")
	t.Cleanup(func() { _ = os.Remove(hold) })
	key, err := d.scope.Key("thread-target")
	require.NoError(t, err)
	b, err := d.Open(t.Context(), driver.OpenRequest{CWD: cwd, Epoch: 1, Resume: &key})
	require.That(t, b != nil && errors.Is(err, driver.ErrDeliveryUnknown), err)
	releaseDetachedCodex(t, hold, b.Close)
	select {
	case _, ok := <-b.Events():
		require.That(t, !ok, "failed open published an event")
	default:
		t.Fatal("failed open left the event stream live")
	}
	require.NoError(t, b.Close())
}

func TestFailedResumeUnverifiedIdentityDoesNotTrustRequestedKey(t *testing.T) {
	for _, mode := range []string{"mismatch_id", "mismatch_session", "resume_error", "bad_history"} {
		t.Run(mode, func(t *testing.T) {
			d, cwd, hold := detachedCodexDriver(t, mode)
			t.Cleanup(func() { _ = os.Remove(hold) })
			resumeKey, err := d.scope.Key("thread-target")
			require.NoError(t, err)
			reg, err := driver.NewRegistry(driver.Instance{
				ID: "codex-test", Kind: "codex", Health: driver.Ready, Driver: d,
			})
			require.NoError(t, err)
			var ctrl execution.Controller
			req := driver.OpenRequest{CWD: cwd, Epoch: 1, Resume: &resumeKey}
			s, err := ctrl.Open(t.Context(), reg, "codex-test", req)
			require.That(t, s != nil && err != nil, "expected partial cleanup binding", s != nil, err)
			t.Cleanup(func() {
				_ = os.Remove(hold)
				_ = s.Close()
			})
			// Only a verified response can narrow cleanup to the requested key.
			want := driver.Source{Epoch: 1}
			switch mode {
			case "bad_history":
				require.That(t, errors.Is(err, driver.ErrHistory), err)
				want.Key = resumeKey
			case "resume_error":
				require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
			default:
				require.That(t, errors.Is(err, native.ErrOwnership), err)
			}
			require.That(t, s.Source() == want, "wrong resume cleanup scope", s.Source(), want)

			// Controller slot stays held while cleanup is pending, then releases after reap.
			_, busy := ctrl.Open(t.Context(), reg, "codex-test", driver.OpenRequest{CWD: cwd, Epoch: 2, Resume: &resumeKey})
			require.That(t, errors.Is(busy, driver.ErrBusy), "controller released uncleaned slot early", busy)
			releaseDetachedCodex(t, hold, s.Close)
		})
	}
}
