//go:build unix

package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
	"github.com/yaocccc/mogu/internal/require"
)

func recordingRequest() driver.RecordingRequest {
	return driver.RecordingRequest{
		Method: "worker.transcript", Version: 1, ID: "00000000-0000-4000-8000-000000000002",
		BeforeRead: func(context.Context) error { return nil },
	}
}

func TestRecordingLiveOnly(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	f := setup(t)
	_, cold := any(f.d).(driver.RecordingReader)
	require.That(t, !cold, "cold driver exposes recordings")
	b := f.resume(t, t.Context())
	defer b.Close()
	r, ok := b.(driver.RecordingReader)
	require.That(t, ok, "live binding cannot read recordings")
	for _, invalidate := range []func(*driver.RecordingRequest){
		func(q *driver.RecordingRequest) { q.BeforeRead = nil },
		func(q *driver.RecordingRequest) {
			q.BeforeRead = func(context.Context) error { return errors.New("revoked") }
		},
		func(q *driver.RecordingRequest) { q.ID = "../other" },
		func(q *driver.RecordingRequest) { q.Version++ },
		func(q *driver.RecordingRequest) { q.Cursor = "123" },
		func(q *driver.RecordingRequest) { q.Method = "session.activity" },
	} {
		req := recordingRequest()
		invalidate(&req)
		page, err := r.ReadRecording(t.Context(), req)
		require.That(t, err != nil && page.Cursor == "" && len(page.Records) == 0)
	}
	req := recordingRequest()
	checks := 0
	req.BeforeRead = func(context.Context) error { checks++; return nil }
	page, err := r.ReadRecording(t.Context(), req)
	require.NoError(t, err)
	require.That(t, checks == 1 && page.Reset && len(page.Records) > 0 && subsession.ValidID(page.Cursor))
	req.Cursor = page.Cursor
	next, err := r.ReadRecording(t.Context(), req)
	require.NoError(t, err)
	require.That(t, checks == 2 && !next.Reset && len(next.Records) == 0 && subsession.ValidID(next.Cursor))
	require.NoError(t, b.Close())
	_, err = r.ReadRecording(t.Context(), req)
	require.That(t, errors.Is(err, driver.ErrClosed))
	wire, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	require.That(t, strings.Count(string(wire), `"type": "prompt"`) == 2, "unexpected recording prompt count")
}

func TestRecordingRejectsIdentityDrift(t *testing.T) {
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	f := setup(t)
	b := f.resume(t, t.Context()).(*liveBinding)
	defer b.Close()
	for _, drift := range []int{1, 2, 3} { // preflight, dispatch, response
		checks := 0
		live := &liveBinding{d: b.d, binding: newBinding(b.c, b.src, func(context.Context) error {
			checks++
			if checks >= drift {
				return driver.ErrHistory
			}
			return nil
		})}
		b.d.active.Store(b.src.Key, live)
		r, ok := any(live).(driver.RecordingReader)
		require.That(t, ok, "no guarded reader")
		page, err := r.ReadRecording(t.Context(), recordingRequest())
		require.Thatf(t, errors.Is(err, driver.ErrHistory) && page.Cursor == "" && len(page.Records) == 0, "drift at %d accepted", drift)
		wire, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
		require.NoError(t, err)
		require.That(t, strings.Count(string(wire), `"type": "get_commands"`) == drift-1 &&
			strings.Count(string(wire), `"type": "prompt"`) == drift/3, "identity checks out of order", drift)
	}
}
