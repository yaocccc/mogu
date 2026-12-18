package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// slowExitPi is the fixture Pi behind a launcher that outlives it. The
// launcher stays within the runtime's exit grace, so a close waits for it
// and still ends cleanly.
func slowExitPi(t *testing.T, linger time.Duration) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "slow-exit-pi")
	script := fmt.Sprintf("#!/bin/sh\n'%s' \"$@\"\nsleep %.1f\n", fixtureScript(t, fakeRPCScript), linger.Seconds())
	require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
	return bin
}

// A connection has one dispatcher. A session actor that waits for its Pi to
// exit stops taking frames, so the next frame for it used to hold every
// later frame of the connection, including those for other sessions.
func TestSlowPiExitKeepsOtherSessionsResponsive(t *testing.T) {
	f := setupPi(t, 0, slowExitPi(t, 500*time.Millisecond))
	w := f.connect(t)
	a, b := w.create(), w.create()
	w.snapshot(a.Session)
	closing := w.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: a.Session})
	for {
		p := readWireEvent[proto.Patch](w, proto.EventSessionPatch)
		if p.Session == a.Session && p.Meta != nil && p.Meta.Phase == proto.PhaseStopping {
			break
		}
	}
	behind := w.send(proto.MethodSessionModels, proto.SessionRef{Session: a.Session})
	var other proto.Snapshot
	w.mustWait(w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: b.Session}), &other)
	_, closed := w.replies[closing]
	require.That(t, !closed && other.Meta.Phase == proto.PhaseLive, "another session waited for a slow Pi exit")

	// The frame that arrived during the exit is served afterwards, in order,
	// by a new Pi: closing a watched, saved session leaves it reopenable.
	w.mustWait(closing, nil)
	var models proto.ModelsResult
	w.mustWait(behind, &models)
	require.That(t, len(models.Models) > 0, "request behind the close was not served", models)
	require.That(t, w.snapshot(a.Session).Meta.Phase == proto.PhaseLive, "session did not restart for the waiting request")
}
