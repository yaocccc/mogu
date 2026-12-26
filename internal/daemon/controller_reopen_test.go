//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func (p *piScenarioRun) reopen() {
	first := p.turn("before", "before close")
	file := p.writerFile()
	id := first.Meta.LogicalID
	require.That(p.t, id != "", "missing logical ID before close")
	err := p.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
	require.That(p.t, err == nil, err)
	p.check("closed", func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })

	// Drop both readers so open cannot just return the old cached view.
	ref := proto.SessionRef{Session: p.h}
	p.observer.call(proto.MethodSessionUnsubscribe, ref, nil)
	err = p.call(proto.MethodSessionUnsubscribe, ref, nil)
	require.That(p.t, err == nil, err)
	var opened proto.SessionOpened
	err = p.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id}, &opened)
	require.That(p.t, err == nil, err)
	require.That(p.t, opened.Session.LogicalID == id && opened.Session.Session != p.h, opened)
	p.note("view:cold subscribe", p.watch(opened.Session.Session))
	require.That(p.t, p.s.ExecutionPath(p.h) == p.path+"-cold", "unexpected cold ownership", p.path)
	cold := p.check("reopened", func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
	require.That(p.t, cold.Meta.LogicalID == id && len(cold.Items) == 2 &&
		cold.Items[0].Text == "before close" && cold.Items[1].Text == "Fixture prompt completed", "lost saved turn")

	require.That(p.t, len(p.journal("start")) == 1, "cold reopen started a writer")
	after := p.turnAt("after", "after reopen", 3)
	require.That(p.t, p.s.ExecutionPath(p.h) == p.path, "unexpected resumed writer", p.path)
	require.That(p.t, len(p.journal("start")) == 2 && p.writerFile() == file, "resume changed the native writer target")
	require.That(p.t, after.Meta.LogicalID == id && len(after.Items) == 4 &&
		after.Items[0].Text == cold.Items[0].Text && after.Items[1].Text == cold.Items[1].Text &&
		after.Items[2].Text == "after reopen" && after.Items[3].Text == "Fixture prompt completed", "resume did not append one turn")
}

// Even a subscribed, unpublished draft can expire. Keep native idle proof
// unavailable during fixture setup, but let dispatch and settlement check it.
func (p *piScenarioRun) gateIdle() {
	p.idleAt = make(chan time.Time, 1)
	gate := filepath.Join(p.root, "hold-controller-idle")
	require.NoError(p.t, os.WriteFile(gate, nil, 0600))
	// An orphaned draft may register several inputs before the first settles.
	var first sync.Once
	daemon.InstallCrashBarrier(p.s, func(stage string) {
		var err error
		switch stage {
		case "registered":
			first.Do(func() { err = os.Remove(gate) })
		case "completed":
			// Protect observer replay and the live-list read from reclamation.
			err = os.WriteFile(gate, nil, 0600)
			p.idleAt <- time.Now()
		}
		if err != nil {
			p.t.Errorf("native idle gate at %s: %v", stage, err)
		}
	})
}

func (p *piScenarioRun) allowIdle() time.Time {
	p.t.Helper()
	// The durable receipt can be visible just before the barrier runs.
	select {
	case start := <-p.idleAt:
		require.NoError(p.t, os.Remove(filepath.Join(p.root, "hold-controller-idle")))
		return start
	case <-time.After(3 * time.Second):
		p.t.Fatal("missing turn settlement")
		return time.Time{}
	}
}

func (p *piScenarioRun) idle() {
	p.turn("active", "leave this session idle")
	// A third connection observes the live list without subscribing to the session.
	monitor := p.connect(p.t)
	raw := callResult[json.RawMessage](monitor, proto.MethodSessionsLive, nil)
	var sessions proto.SessionsLive
	require.NoError(p.t, json.Unmarshal(raw, &sessions))
	live := sessions.Sessions
	require.That(p.t, len(live) == 1 && live[0].Session == p.h && live[0].Phase == proto.PhaseLive, live)
	p.note("reply:sessions.live", raw)

	// Dropping both sockets must not cut the writer's idle interval short.
	start := p.allowIdle()
	p.observer.c.CloseNow()
	p.w.c.CloseNow()
	for {
		event := readWireEvent[json.RawMessage](monitor, proto.EventSessionsLive)
		var update proto.SessionsLive
		require.NoError(p.t, json.Unmarshal(event, &update))
		if len(update.Sessions) == 0 {
			require.That(p.t, time.Since(start) >= p.cfg.IdleTimeout, "writer stopped before idle timeout")
			break
		}
	}
	p.w = monitor
	var stopped proto.SessionsLive
	err := p.call(proto.MethodSessionsLive, nil, &stopped)
	require.That(p.t, err == nil && len(stopped.Sessions) == 0, err, stopped)
}

func (p *piScenarioRun) history() {
	// Each prompt fits the small window on its own, but the two cannot fit together.
	first, second := strings.Repeat("a", 1500), strings.Repeat("b", 1500)
	p.turn("older", first)
	full := p.turnAt("newer", second, 3)
	require.That(p.t, full.ItemBase == 0 && len(full.Items) == 4 &&
		full.Items[0].Text == first && full.Items[1].Text == "Fixture prompt completed" &&
		full.Items[2].Text == second && full.Items[3].Text == "Fixture prompt completed", "expected two ordered turns")

	var tail proto.Snapshot
	err := p.call(proto.MethodSessionSubscribe, proto.SessionRef{Session: p.h, MaxBytes: 2048}, &tail)
	require.That(p.t, err == nil, err)
	require.That(p.t, tail.ItemBase > 0 && len(tail.Items) > 0 && tail.ItemBase+len(tail.Items) == len(full.Items),
		"expected a proper suffix", tail.ItemBase, len(tail.Items))
	var earlier proto.SessionHistoryPage
	err = p.call(proto.MethodSessionHistory, proto.SessionHistoryParams{
		Session: p.h, Revision: tail.Revision, Before: tail.ItemBase, MaxBytes: 4096,
	}, &earlier)
	require.That(p.t, err == nil, err)
	require.That(p.t, earlier.Revision == tail.Revision && earlier.ItemBase == 0 && len(earlier.Items) == tail.ItemBase,
		"history did not reach the beginning at the requested revision")
	require.That(p.t, reflect.DeepEqual(append(earlier.Items, tail.Items...), full.Items), "history pages lost, duplicated or reordered items")
}
