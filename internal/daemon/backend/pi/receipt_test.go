//go:build unix

package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// A prompt named "held" cannot receive its reply until this peer has actually
// read abort. The other fixtures corrupt a correlated response, not its ID.
func receiptPeer(t *testing.T, f *fixture) {
	t.Helper()
	const peer = `#!/usr/bin/env python3
import json, os, pathlib, sys
root = pathlib.Path(os.environ['MOGU_TEST_DIR'])
path = sys.argv[sys.argv.index('--session') + 1]
assert pathlib.Path(path).is_relative_to(root) and os.environ['HOME'] == str(root)
held = None
steering = []
for line in sys.stdin:
    q = json.loads(line); typ = q['type']
    r = dict(type='response', id=q['id'], command=typ, success=True)
    if typ == 'get_state': r['data'] = dict(sessionFile=path, sessionId='seed-id', isStreaming=False, isCompacting=False, pendingMessageCount=0)
    if typ == 'get_state' and (root/'activity').exists():
        r['data'].update(json.loads((root/'activity').read_text()))
    if typ == 'prompt' and q.get('streamingBehavior') == 'steer':
        assert set(q) == {'type','id','message','streamingBehavior'}
        if not steering: print(json.dumps(dict(type='agent_start')))
        steering.append(q['message'])
        print(json.dumps(dict(type='queue_update', steering=steering, followUp=[])))
        print(json.dumps(dict(r, data=dict(disposition='queued'))), flush=True)
        if len(steering) == 2:
            while steering:
                steering.pop(0)
                print(json.dumps(dict(type='queue_update', steering=steering, followUp=[])))
                for event in ('message_start', 'message_end'):
                    print(json.dumps(dict(type=event, message=dict(role='user', timestamp=1, content='transformed'))), flush=True)
        continue
    if typ == 'prompt':
        assert 'streamingBehavior' not in q
        msg = q['message']
        (root/msg).write_text(q['id'])
        r['data'] = {'disposition':'started'}
        if msg in ('handled', 'queued', 'started'):
            r['data']['disposition'] = msg
        if msg == 'new-mode': r['data']['disposition'] = 'future'
        if msg == 'absent-disposition': del r['data']
        with (root/'prompts').open('a') as out: print(msg, file=out)
        if msg == 'held': held = r; continue
        if msg == 'truncated':
            print(json.dumps(r).split('"data":')[0]+'"data":', flush=True)
            continue
        if msg == 'missing': del r['success']
        if msg == 'null': r['success'] = None
        if msg == 'string': r['success'] = 'false'
        if msg == 'wrong': r.update(command='abort', success=False)
        if msg == 'wrong-positive': r['command'] = 'abort'
        if msg == 'null-command': r['command'] = None
        if msg == 'rejected': r.update(success=False,error='busy')
        if msg == 'omitted-command': del r['command']
    if typ == 'abort' and held:
        print(json.dumps(held), flush=True); held = None
    print(json.dumps(r), flush=True)
`
	bin := filepath.Join(f.root, "receipt-peer")
	require.NoError(t, os.WriteFile(bin, []byte(peer), 0700))
	f.d.cfg.Bin = bin
}

func TestPiQueuedUserIdentity(t *testing.T) {
	f := setup(t)
	receiptPeer(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	write(t, filepath.Join(f.root, "activity"), map[string]any{
		"isStreaming": true, "thinkingLevel": "medium", "model": map[string]string{"id": "fixture-model", "provider": "test"},
	})
	for _, op := range []string{"A", "B"} {
		r, err := b.Send(ctx, driver.Input{OperationID: op, Intent: "steer", Text: "same"})
		require.That(t, err == nil && r.Disposition == driver.Handled, r, err)
	}
	// Both starts and ends repeat the exact same native payload and timestamp.
	for _, want := range []string{"A", "A", "B", "B"} {
		e := nextEvent(t, ctx, b)
		for e.Kind != driver.UserUpdated {
			e = nextEvent(t, ctx, b)
		}
		rows := e.Live.Items
		require.That(t, rows[0].OperationID == "A" && rows[len(rows)-1].OperationID == want, rows)
		if want == "B" {
			require.That(t, len(rows) == 2 && rows[0].ID != rows[1].ID, rows)
		}
	}
}

func TestMultiBackendPiCorrelatedReceipt(t *testing.T) {
	f := setup(t)
	receiptPeer(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	for _, activity := range []string{
		`{"isStreaming":true}`, `{"isCompacting":true}`, `{"pendingMessageCount":1}`,
		`{"isStreaming":null}`, `{"pendingMessageCount":-1}`, `{"PendingMessageCount":0}`,
		`{"steering":["private"]}`, `{"followUp":["private"]}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(f.root, "activity"), []byte(activity), 0600))
		require.That(t, b.(driver.NextChecker).CheckNext(ctx) != nil, "preflight accepted", activity)
		r, err := b.Send(ctx, driver.Input{OperationID: "blocked", Text: "blocked"})
		require.That(t, r.State == driver.NotWritten && (errors.Is(err, driver.ErrBusy) || errors.Is(err, driver.ErrUnavailable)), activity, r, err)
	}
	require.NoError(t, os.Remove(filepath.Join(f.root, "activity")))
	var expected []string
	for _, tc := range []struct {
		name  string
		state driver.Delivery
	}{
		{"truncated", driver.Unknown}, {"missing", driver.Unknown}, {"null", driver.Unknown}, {"string", driver.Unknown},
		{"wrong", driver.Unknown}, {"wrong-positive", driver.Unknown}, {"null-command", driver.Unknown},
		{"queued", driver.Unknown}, {"new-mode", driver.Unknown}, {"absent-disposition", driver.Unknown}, {"rejected", driver.Rejected}, {"omitted-command", driver.Accepted},
	} {
		r, e := b.Send(ctx, driver.Input{OperationID: tc.name, Text: tc.name})
		require.Thatf(t, r.State == tc.state && errors.Is(e, driver.ErrDeliveryUnknown) == (tc.state == driver.Unknown) && (e == nil) == (tc.state == driver.Accepted), "%s: %v, %v", tc.name, r, e)
		if tc.state == driver.Unknown {
			id, err := os.ReadFile(filepath.Join(f.root, tc.name))
			require.NoError(t, err)
			require.That(t, len(id) > 0 && r.AckID == string(id) && r.Disposition == "", tc.name, r)
		}
		expected = append(expected, tc.name)
	}
	for _, mode := range []string{"started", "handled"} {
		r, e := b.Send(ctx, driver.Input{OperationID: mode, Text: mode})
		require.NoError(t, e)
		id, err := os.ReadFile(filepath.Join(f.root, mode))
		require.NoError(t, err)
		require.That(t, len(id) > 0 && r.State == driver.Accepted && r.AckID == string(id) && string(r.Disposition) == mode && r.TurnID == "" && r.MessageID == "", mode, r, string(id))
		expected = append(expected, mode)
	}
	raw, err := os.ReadFile(filepath.Join(f.root, "prompts"))
	require.Thatf(t, err == nil && strings.TrimSpace(string(raw)) == strings.Join(expected, "\n"), "native prompt sequence %q: %v", raw, err)
}

func TestMultiBackendPiWriteBarrier(t *testing.T) {
	f := setup(t)
	receiptPeer(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	live := b.(*binding)
	verify := live.verify
	pre, release := make(chan struct{}), make(chan struct{})
	first := true
	live.verify = func(q context.Context) error {
		if first {
			first = false
			close(pre)
			select {
			case <-release:
			case <-q.Done():
				return q.Err()
			}
		}
		return verify(q)
	}
	wb := b.(driver.WriteBarrier)
	written := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		r, e := wb.SendWritten(ctx, driver.Input{OperationID: "held", Text: "held"}, written)
		if e == nil && r.State != driver.Accepted {
			e = errors.New("missing acknowledgement")
		}
		result <- e
	}()
	select {
	case <-pre:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-written:
		t.Fatal("write signalled before preflight")
	default:
	}
	close(release)
	select {
	case <-written:
	case <-ctx.Done():
		t.Fatal("write waited for ack")
	}
	select {
	case <-result:
		t.Fatal("premature ack")
	default:
	}
	require.NoError(t, b.Stop(ctx))
	require.NoError(t, <-result)
	failed := make(chan struct{})
	r, err := wb.SendWritten(ctx, driver.Input{}, failed)
	require.That(t, r.State == driver.NotWritten && err != nil, r, err)
	select {
	case <-failed:
	default:
		t.Fatal("preflight rejection stranded barrier")
	}
}
