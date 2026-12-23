//go:build unix

package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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
	reader, ok := b.(driver.InitialStateProvider)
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
	for _, mode := range []string{"consumed", "retained", "unanswered", "startup", "compact", "newer"} {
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
compact = mode in ('compact', 'newer')
for line in sys.stdin:
    q = json.loads(line)
    typ, data = q['type'], {}
    if typ == 'get_state':
        data = dict(sessionId='seed-id', sessionFile=path, model=dict(provider='p',id='m',baseUrl='private'), pendingMessageCount=int(mode=='retained'))
        if mode == 'startup':
            data['model']['contextWindow'] = 8000
            if n == 0:
                data.update(sessionName='native',isCompacting=True,followUp=['queued'],pendingMessageCount=1)
    if typ == 'prompt':
        emit(type='agent_start')
        if compact:
            emit(type='queue_update',followUp=['queued'])
        emit(type='agent_settled' if compact or mode == 'startup' else 'turn_end')
        data = dict(disposition='started')
    if typ == 'get_session_stats':
        n += 1
        if n == 1 and mode == 'unanswered':
            emit(type='thinking_level_changed',level='high')
            continue
        data = dict(tokens=dict(total=n),cost=0,contextUsage=dict(tokens=n,percent=n/10,contextWindow=1000))
        if mode == 'startup':
            del data['contextUsage']
        elif compact:
            data['tokens']['total'] = [100,150,200][n-1]
            if n == 2:
                held = dict(type='response',command=typ,id=q['id'],success=True,data=data)
                emit(type='compaction_start')
                if mode == 'newer':
                    emit(type='queue_update',followUp=['new'])
                emit(type='compaction_end')
                continue
        elif n == 2:
            emit(type='queue_update',steering=[],followUp=['queued'])
    if typ == 'abort':
        if compact:
            emit(**held)
        else:
            emit(type='agent_settled')
    emit(type='response',command=typ,id=q['id'],success=True,data=data)
`
	require.NoError(t, os.WriteFile(f.d.cfg.Bin, []byte(peer), 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	initial := b.(*binding).InitialState()
	require.That(t, initial.Model != nil && initial.Model.ID == "m" && (initial.Stats == nil) == (mode == "unanswered"), initial)
	encoded, encodeErr := json.Marshal(initial.Model)
	require.NoError(t, encodeErr)
	require.That(t, !bytes.Contains(encoded, []byte("baseUrl")) && !bytes.Contains(encoded, []byte("private")), "private model endpoint exposed")
	if mode == "startup" {
		e := nextEvent(t, ctx, b)
		require.That(t, e.Kind == driver.IdentityReady && e.Text == "native", e)
		require.That(t, initial.Compacting != nil && *initial.Compacting && initial.Queue != nil && len(initial.Queue.FollowUp) == 1 && initial.Queue.FollowUp[0] == "queued", initial)
		require.That(t, initial.Stats.Total == 1 && initial.Stats.ContextWindow == 8000, initial.Stats)
	} else {
		require.That(t, initial.Queue == nil && initial.Compacting == nil, "missing state treated as empty")
	}
	if mode == "unanswered" {
		require.That(t, nextEvent(t, ctx, b).Kind == driver.IdentityReady)
		e := nextEvent(t, ctx, b)
		require.That(t, e.State != nil && e.State.Thinking != nil && *e.State.Thinking == "high", "lost staged event")
	}
	_, err := b.Send(ctx, driver.Input{OperationID: "one", Text: "hello"})
	require.NoError(t, err)
	queued := initial.Queue != nil
	var settled, compacting, replaced bool
	for {
		e := nextEvent(t, ctx, b)
		if e.Kind == driver.TurnEnded {
			settled = true
		}
		if e.State == nil {
			continue
		}
		if c := e.State.Compacting; c != nil && (mode == "compact" || mode == "newer") {
			if compacting && !*c {
				// Release the old stats reply only after the pump processed both edges.
				require.NoError(t, b.Stop(ctx))
			}
			compacting = *c
		}
		if q := e.State.Queue; q != nil {
			if len(q.FollowUp) == 0 {
				require.That(t, queued && mode != "newer", "duplicate or stale queue clear")
			}
			queued = len(q.FollowUp) == 1
			replaced = queued && q.FollowUp[0] == "new"
			require.That(t, queued || settled && mode != "retained", "queue cleared without evidence")
		}
		if s := e.State.Stats; s != nil {
			switch mode {
			case "startup":
				require.That(t, settled && !queued && s.Total == 2 && s.ContextWindow == 8000, s, queued)
				return
			case "compact", "newer":
				require.That(t, settled && s.Total == 200 && s.ContextTokens != nil && *s.ContextTokens == 3, s)
				require.That(t, queued == (mode == "newer") && replaced == queued, mode, queued, replaced)
				return
			}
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

func TestPiInitialDisplayRejectsAmbiguousSettings(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		raw := json.RawMessage(`{"sessionName":"native","isCompacting":true,"followUp":["q"],"model":{"provider":"test","id":"fixture-second","name":"Second","contextWindow":128000},"thinkingLevel":"medium"}`)
		u, name := initialDisplay(raw)
		require.That(t, name == "native" && u != nil && u.Model != nil && u.Model.Provider == "test" && u.Model.ID == "fixture-second" && u.Model.ContextWindow == 128000 &&
			u.Thinking != nil && *u.Thinking == "medium" && u.Compacting != nil && *u.Compacting && u.Queue != nil && slices.Equal(u.Queue.FollowUp, []string{"q"}), u, name)
	})
	for _, tc := range []struct {
		name             string
		raw              string
		expectNilModel   bool
		expectCompacting bool
	}{
		{
			name:             "duplicate_model_id_alias",
			raw:              `{"sessionName":"keep","isCompacting":true,"followUp":["q"],"model":{"provider":"test","id":"fixture-model","ID":"fixture-second"},"thinkingLevel":"medium"}`,
			expectNilModel:   true,
			expectCompacting: true,
		},
		{
			name:             "duplicate_model_id_exact",
			raw:              `{"sessionName":"keep","isCompacting":true,"followUp":["q"],"model":{"provider":"test","id":"fixture-model","id":"fixture-second"},"thinkingLevel":"medium"}`,
			expectNilModel:   true,
			expectCompacting: true,
		},
		{
			name:             "duplicate_model_object_alias",
			raw:              `{"sessionName":"keep","isCompacting":false,"followUp":["q"],"model":{"provider":"test","id":"fixture-model"},"Model":{"id":"fixture-second"},"thinkingLevel":"medium"}`,
			expectNilModel:   true,
			expectCompacting: false,
		},
		{
			name:             "duplicate_model_object_null",
			raw:              `{"sessionName":"keep","isCompacting":false,"followUp":["q"],"model":null,"Model":{"provider":"test","id":"fixture-second"},"thinkingLevel":"medium"}`,
			expectNilModel:   true,
			expectCompacting: false,
		},
		{
			name:             "duplicate_model_provider_alias",
			raw:              `{"sessionName":"keep","isCompacting":false,"followUp":["q"],"model":{"provider":"other","Provider":"test","id":"fixture-second"},"thinkingLevel":"medium"}`,
			expectNilModel:   true,
			expectCompacting: false,
		},
		{
			name:             "duplicate_model_provider_exact",
			raw:              `{"sessionName":"keep","isCompacting":false,"followUp":["q"],"model":{"provider":"other","provider":"test","id":"fixture-second"},"thinkingLevel":"medium"}`,
			expectNilModel:   true,
			expectCompacting: false,
		},
		{
			name:             "duplicate_thinking_alias",
			raw:              `{"sessionName":"keep","isCompacting":true,"followUp":["q"],"model":{"provider":"test","id":"fixture-second"},"thinkingLevel":"high","ThinkingLevel":"medium"}`,
			expectNilModel:   false,
			expectCompacting: true,
		},
		{
			name:             "duplicate_thinking_exact",
			raw:              `{"sessionName":"keep","isCompacting":false,"followUp":["q"],"model":{"provider":"test","id":"fixture-second"},"thinkingLevel":"high","thinkingLevel":"medium"}`,
			expectNilModel:   false,
			expectCompacting: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, name := initialDisplay(json.RawMessage(tc.raw))
			require.That(t, name == "keep" && u != nil, u, name)
			require.That(t, u.Compacting != nil && *u.Compacting == tc.expectCompacting, u)
			require.That(t, u.Queue != nil && slices.Equal(u.Queue.FollowUp, []string{"q"}), u)
			require.That(t, u.Thinking == nil, "conflicting settings must not attest Thinking", u)
			if tc.expectNilModel {
				require.That(t, u.Model == nil, "conflicting model must not attest Model", u)
			} else {
				require.That(t, u.Model != nil && u.Model.Provider == "test" && u.Model.ID == "fixture-second", u)
			}
		})
	}
}
