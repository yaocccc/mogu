//go:build unix

package pi

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiLiveMetadata(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	reader, ok := b.(interface{ InitialState() *driver.StateUpdate })
	require.That(t, ok, "binding missing initial display state")
	initial := reader.InitialState()
	require.That(t, initial != nil && initial.Model != nil && initial.Model.Name == "fixture-model" && initial.Model.ContextWindow == 200000 && initial.Thinking != nil && *initial.Thinking == "medium", initial)
	stats := initial.Stats
	require.That(t, stats != nil && stats.Total == 200 && stats.HasCost && stats.Cost == .125 && stats.ContextTokens != nil && *stats.ContextTokens == 200 && stats.ContextPercent != nil && *stats.ContextPercent == .1, stats)

	_, err := b.Send(ctx, driver.Input{OperationID: "switch", Intent: "next", Text: "hello", Provider: "test", Model: "fixture-second", Thinking: "low"})
	require.NoError(t, err)
	var seq uint64
	switched := false
	for {
		e := nextEvent(t, ctx, b)
		require.That(t, e.Seq > seq, e.Seq)
		seq = e.Seq
		if s := e.State; s != nil && s.Model != nil {
			switched = s.Model.Name == "fixture-second" && s.Model.ContextWindow == 200000 && s.Thinking != nil && *s.Thinking == "low"
		}
		if e.Kind == driver.TurnStarted {
			require.That(t, switched && initial.Model.ID == "fixture-model" && *initial.Thinking == "medium", "verified settings missing or initial snapshot mutated")
			return
		}
	}
}

func TestPiLiveStatsRefresh(t *testing.T) {
	for _, mode := range []string{"consumed", "retained", "unanswered"} {
		t.Run(mode, func(t *testing.T) { checkStatsRefresh(t, mode) })
	}
}

func checkStatsRefresh(t *testing.T, mode string) {
	f := setup(t)
	f.d.cfg.Bin = filepath.Join(f.root, mode)
	const peer = `#!/usr/bin/env python3
import json, sys, os, pathlib
path = sys.argv[sys.argv.index('--session') + 1]
assert pathlib.Path(path).is_relative_to(os.environ['MOGU_TEST_DIR'])
mode = pathlib.Path(sys.argv[0]).name
def emit(**event): print(json.dumps(event), flush=True)
n = 0
for line in sys.stdin:
    q = json.loads(line)
    typ, data = q['type'], {}
    if typ == 'get_state':
        data = dict(sessionId='seed-id', sessionFile=path, model=dict(provider='p',id='m',baseUrl='private'), pendingMessageCount=int(mode=='retained'))
    if typ == 'prompt':
        emit(type='agent_start')
        emit(type='turn_end')
        data = dict(disposition='started')
    if typ == 'get_session_stats':
        n += 1
        if n == 1 and mode == 'unanswered':
            emit(type='thinking_level_changed',level='high')
            continue
        if n == 2:
            emit(type='queue_update',steering=[],followUp=['queued'])
        data = dict(tokens=dict(total=n),cost=0,contextUsage=dict(tokens=n,percent=n/10,contextWindow=1000))
    if typ == 'abort':
        emit(type='agent_settled')
    emit(type='response',command=typ,id=q['id'],success=True,data=data)
`
	require.NoError(t, os.WriteFile(f.d.cfg.Bin, []byte(peer), 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	initial := b.(*liveBinding).InitialState()
	require.That(t, initial.Model.BaseURL == "" && (initial.Stats == nil) == (mode == "unanswered"), initial)
	if mode == "unanswered" {
		require.That(t, nextEvent(t, ctx, b).Kind == driver.IdentityReady)
		e := nextEvent(t, ctx, b)
		require.That(t, e.State != nil && e.State.Thinking != nil && *e.State.Thinking == "high", "lost staged event")
	}
	_, err := b.Send(ctx, driver.Input{OperationID: "one", Text: "hello"})
	require.NoError(t, err)
	var queued, settled bool
	for {
		e := nextEvent(t, ctx, b)
		if e.Kind == driver.TurnEnded {
			settled = true
		}
		if e.State == nil {
			continue
		}
		if q := e.State.Queue; q != nil {
			queued = len(q.FollowUp) == 1
			require.That(t, queued || settled && mode != "retained", "queue cleared without evidence")
		}
		if s := e.State.Stats; s != nil {
			require.That(t, s.HasCost == (settled || mode != "unanswered") && s.ContextTokens != nil && s.ContextPercent != nil, s)
			if !settled {
				total := 1
				if mode == "unanswered" {
					total = 0
				}
				require.That(t, s.Total == total && *s.ContextTokens == 2 && *s.ContextPercent == .2, s)
				require.NoError(t, b.Stop(ctx))
			} else {
				require.That(t, s.Total == 3 && *s.ContextTokens == 3, s)
				require.That(t, queued == (mode == "retained"), mode, queued)
				return
			}
		}
	}
}
