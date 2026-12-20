//go:build unix

package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDequeueNative(t *testing.T) {
	f := setup(t)
	t.Setenv("MOGU_TEST_BRIDGE", "")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	d, ok := b.(driver.Dequeuer)
	require.That(t, ok, "live Pi binding lacks native dequeue")
	const text = "  重复🪴\n\ttext  "
	for _, in := range []driver.Input{
		{OperationID: "start", Text: "/controller-hold"},
		{OperationID: "one", Intent: "steer", Text: text},
		{OperationID: "two", Intent: "steer", Text: text},
		{OperationID: "three", Intent: "followUp", Text: " next\n"},
	} {
		in.Provider, in.Model = "test", "fixture-model"
		r, err := b.Send(ctx, in)
		require.That(t, err == nil && r.State == driver.Accepted && (in.Intent == "" || r.Disposition == driver.Queued), in, r, err)
	}
	q, err := d.Dequeue(ctx)
	require.That(t, err == nil && slices.Equal(q.Steering, []string{text, text}) && slices.Equal(q.FollowUp, []string{" next\n"}), q, err)
	q, err = d.Dequeue(ctx)
	require.That(t, err == nil && q.Steering != nil && q.FollowUp != nil && len(q.Steering)+len(q.FollowUp) == 0, q, err)
}

// Insert data verbatim so that even duplicate fields reach the adapter.
func dequeuePeer(t *testing.T, f *fixture) {
	t.Helper()
	const peer = `#!/usr/bin/env python3
import json, os, pathlib, sys
root = pathlib.Path(os.environ['MOGU_TEST_DIR'])
path = sys.argv[sys.argv.index('--session') + 1]
assert pathlib.Path(path).is_relative_to(root) and os.environ['HOME'] == str(root)
session = 'seed-id'
for line in sys.stdin:
    q = json.loads(line); typ = q['type']
    r = dict(type='response', id=q['id'], command=typ, success=True)
    if typ == 'get_state': r['data'] = dict(sessionFile=path, sessionId=session)
    if typ == 'clear_queue':
        assert set(q) == {'type','id'}
        with (root/'actions').open('a') as out: print(typ, file=out)
        mode = (root/'mode').read_text()
        if mode in ('reject','wrong'):
            r.update(success=False, error='private-native-diagnostic')
            if mode == 'wrong': r.update(command='abort')
        elif mode == 'drift':
            session = 'different-id'
            r['data'] = dict(steering=['stale'], followUp=[])
        elif mode == 'exit': sys.exit('private-native-diagnostic')
        elif mode != 'missing':
            print(json.dumps(r)[:-1] + ',"data":' + mode + '}', flush=True); continue
    print(json.dumps(r), flush=True)
`
	f.d.cfg.Bin = filepath.Join(f.root, "dequeue-peer")
	require.NoError(t, os.WriteFile(f.d.cfg.Bin, []byte(peer), 0700))
}

func TestPiDequeueReceipts(t *testing.T) {
	f := setup(t)
	dequeuePeer(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	d := b.(driver.Dequeuer)
	mode(t, f, `{"steering":["","\ud83e\udeb4"],"followUp":["\\ud800","\ufffd"]}`)
	q, err := d.Dequeue(ctx)
	require.That(t, err == nil && slices.Equal(q.Steering, []string{"", "🪴"}) && slices.Equal(q.FollowUp, []string{`\ud800`, "\ufffd"}), q, err)
	cases := []string{
		"reject", "wrong", "missing", `null`, `{}`, `{"steering":[]}`, `{"followUp":[]}`,
		`{"steering":null,"followUp":[]}`, `{"steering":["partial"],"followUp":null}`,
		`{"steering":[null],"followUp":[]}`, `{"steering":[],"followUp":["partial",null]}`,
		`{"steering":[1],"followUp":[]}`, `{"steering":[],"followUp":{}}`,
		`{"steering":[],"followUp":[false]}`, `{"steering":[],"followup":[]}`,
		`{"steering":["lost"],"steering":[],"followUp":[]}`,
		`{"steering":["\ud800"],"followUp":[]}`, `{"steering":[],"followUp":["\udc00"]}`, "exit",
	}
	for _, bad := range cases {
		mode(t, f, bad)
		q, err := d.Dequeue(ctx)
		want := driver.ErrDeliveryUnknown
		if bad == "reject" {
			want = driver.ErrUnavailable
		}
		require.That(t, errors.Is(err, want) && q.Steering == nil && q.FollowUp == nil, bad, q, err)
		require.That(t, !strings.Contains(err.Error(), "private-native-diagnostic"), bad, err)
		if bad == "reject" {
			require.That(t, err == driver.ErrUnavailable, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(f.root, "actions"))
	require.That(t, err == nil && string(raw) == strings.Repeat("clear_queue\n", 1+len(cases)), string(raw), err)
}

func TestPiDequeueFences(t *testing.T) {
	f := setup(t)
	dequeuePeer(t, f)
	mode(t, f, `{"steering":["stale"],"followUp":[]}`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx).(*liveBinding)
	defer b.Close()
	verify := b.verify
	// Retire the owner while get_state is outstanding, first before the
	// write and then during authentication of a successful native reply.
	for _, retireAt := range []int{1, 2} {
		checks := 0
		b.verify = func(ctx context.Context) error {
			checks++
			err := verify(ctx)
			if checks == retireAt {
				r, sendErr := b.Send(ctx, driver.Input{OperationID: "busy", Text: "not sent"})
				require.That(t, sendErr == driver.ErrBusy && r.State == driver.NotWritten, r, sendErr)
				f.d.active.Delete(f.k)
			}
			return err
		}
		q, err := b.Dequeue(ctx)
		require.That(t, errors.Is(err, driver.ErrClosed) && errors.Is(err, driver.ErrDeliveryUnknown) == (retireAt == 2), retireAt, err)
		require.That(t, q.Steering == nil && q.FollowUp == nil, q)
		f.d.active.Store(f.k, b)
	}
	b.verify = verify
	mode(t, f, "drift")
	q, err := b.Dequeue(ctx)
	require.That(t, errors.Is(err, driver.ErrHistory) && errors.Is(err, driver.ErrDeliveryUnknown) && q.Steering == nil && q.FollowUp == nil, q, err)
	_, err = b.Dequeue(ctx)
	require.That(t, err == driver.ErrHistory, err)
	raw, err := os.ReadFile(filepath.Join(f.root, "actions"))
	require.That(t, err == nil && string(raw) == "clear_queue\nclear_queue\n", string(raw), err)
}
