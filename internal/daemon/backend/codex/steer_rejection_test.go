//go:build unix

package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSteerRejection(t *testing.T) {
	for _, mode := range []string{"exact", "other", "data", "start"} {
		t.Run(mode, func(t *testing.T) {
			r := setup(t)
			r.config(t, `{"holdTurn":true}`)
			// Let preflight observe active. Only once the steer reaches the
			// native peer does the original turn finish, before the refusal.
			wrapper := fmt.Sprintf(`#!/usr/bin/env python3
import json, runpy, sys
sys.stdin = ()
peer = runpy.run_path(%q, run_name='__main__')
mode = %q
for line in sys.__stdin__:
    frame = json.loads(line)
    method = frame.get('method')
    if method in ('turn/start', 'turn/steer'):
        peer['count']('attempt/' + method)
    if method == 'turn/steer' or (method == 'turn/start' and mode == 'start'):
        if method == 'turn/steer':
            t = peer['read'](frame['params']['threadId'])
            peer['finish'](t, t['turns'][-1])
        error = dict(code=-32600, message='no active turn to steer')
        if mode == 'other': error['message'] += ' private'
        if mode == 'data': error['data'] = 'private'
        peer['emit'](dict(id=frame['id'], error=error))
    else:
        peer['handle'](frame)
`, r.d.bin, mode)
			r.d.bin = filepath.Join(r.root, "rejection-peer")
			require.NoError(t, os.WriteFile(r.d.bin, []byte(wrapper), 0700))
			b := r.open(t, nil)
			waitKind(t, b, driver.IdentityReady)
			in := input("refused")
			var first driver.Receipt
			if mode != "start" {
				var err error
				first, err = b.Send(t.Context(), input("original"))
				require.That(t, err == nil && first.State == driver.Accepted, first, err)
				waitKind(t, b, driver.TurnStarted)
				in.Intent = "steer"
			}
			rec, err := b.Send(t.Context(), in)
			var remote *rpc.RemoteError
			require.That(t, errors.As(err, &remote) && remote.Code == -32600, rec, err)
			require.That(t, !strings.Contains(err.Error(), "no active turn") && !strings.Contains(err.Error(), "private"), err)
			if mode != "start" {
				end := waitKind(t, b, driver.TurnEnded)
				require.That(t, end.TurnID == first.TurnID, end)
			}
			if mode != "exact" {
				require.That(t, rec.State == driver.Unknown && errors.Is(err, driver.ErrDeliveryUnknown), rec, err)
				return
			}
			require.That(t, rec.State == driver.Rejected && !errors.Is(err, driver.ErrDeliveryUnknown), rec, err)
			require.That(t, r.count(t, "attempt/turn/start") == 1 && r.count(t, "attempt/turn/steer") == 1)
			r.config(t, `{}`)
			next, err := b.Send(t.Context(), input("explicit next"))
			require.That(t, err == nil && next.State == driver.Accepted && next.TurnID != first.TurnID, next, err)
			end := waitKind(t, b, driver.TurnEnded)
			require.That(t, end.TurnID == next.TurnID, end)
			require.That(t, r.count(t, "attempt/turn/start") == 2 && r.count(t, "attempt/turn/steer") == 1)
		})
	}
}
