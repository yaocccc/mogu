package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func timerCard(start time.Time) view.PluginCard {
	return view.PluginCard{
		ID: "demo.timers", Title: "Timers",
		Blocks: []view.DisplayBlock{{Kind: "list", Key: "items", Rows: []view.DisplayRow{
			{Key: "1", Spans: []view.PluginSpan{{Text: "plain"}}, Timer: &view.DisplayTimer{StartedAt: start.UnixMilli()}},
			{Key: "2", Spans: []view.PluginSpan{{Text: "second"}}, Timer: &view.DisplayTimer{StartedAt: start.Add(-time.Minute).UnixMilli()}},
		}}},
	}
}

func TestPluginTimerClock(t *testing.T) {
	m, d := wideFixture(t)
	synctest.Test(t, func(t *testing.T) {
		m.skew = 37*time.Second + 250*time.Millisecond
		card := timerCard(time.Now().Add(25 * time.Second))
		m.openPluginView(&view.PluginView{Container: "modal", Title: "Time", Blocks: card.Blocks})
		require.That(t, m.top() != nil)
		// Update arms the next tick before Bubble Tea calls View.
		ok, delay := m.needsTick(time.Now())
		if !ok || delay != 750*time.Millisecond {
			t.Errorf("first tick = %v, %v", ok, delay)
		}
		cmd := m.ensureTick()
		require.That(t, cmd != nil)
		mustContain(t, m, "plain  12s", "second  1m12s")
		_, next := m.Update(cmd())
		mustContain(t, m, "plain  13s", "second  1m13s")
		require.That(t, next != nil)
		// Only a clock command, not a batch with subscription or read work.
		_, ok = next().(tickMsg)
		require.That(t, ok)
		mustContain(t, m, "plain  14s", "second  1m14s")
	})
	noQueuedRequest(t, d)
}

func TestPluginTimerNamedInspector(t *testing.T) {
	m, d, tb := toolViewSession(t, 52, 21)
	card := timerCard(time.Date(2000, 1, 1, 0, 0, 25, 0, time.UTC)) // synctest epoch + 25s
	d.on(proto.MethodSessionToolView, fixedReply(proto.ToolViewResult{Open: view.PluginView{Container: "inspector", Title: "Report", Blocks: card.Blocks}}, nil))
	press(t, m, key(tea.KeyF7), key(tea.KeyEnter))
	onlyToolView(t, d, tb, "w", "target-0")
	synctest.Test(t, func(t *testing.T) {
		m.skew = 37 * time.Second
		// The named view, not a busy parent session, must drive the clock.
		m.running, tb.snapshot.Meta.Busy, tb.scrollbarUntil = nil, false, time.Time{}
		mustContain(t, m, "plain  12s", "second  1m12s")
		cmd := m.ensureTick()
		require.That(t, cmd != nil)
		_, next := m.Update(cmd())
		mustContain(t, m, "plain  13s", "second  1m13s")
		require.That(t, next != nil && m.namedPane().named.pending == 0)
	})
	noQueuedRequest(t, d)
}

func TestPluginTimerBrowser(t *testing.T) {
	m, d := wideFixture(t)
	synctest.Test(t, func(t *testing.T) {
		m.skew = 37 * time.Second
		start := time.Now().Add(25 * time.Second)
		card := timerCard(start)
		row := view.DisplayRow{Spans: []view.PluginSpan{{Text: "job"}}, Collapsed: true,
			Timer: &view.DisplayTimer{StartedAt: start.Add(-5 * time.Second).UnixMilli()}, Blocks: card.Blocks}
		doc := view.PluginView{Container: "modal", Title: "Report", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}}
		m.openPluginView(&doc)
		mustContain(t, m, "Report", "job  17s", "plain  12s")
		m.skew += time.Second
		mustContain(t, m, "job  18s", "plain  13s")
	})
	noQueuedRequest(t, d)
}

func TestPluginTimerHiddenBranchStops(t *testing.T) {
	m, d := wideFixture(t)
	synctest.Test(t, func(t *testing.T) {
		card := timerCard(time.Now())
		blocks := []view.DisplayBlock{{Kind: "tabs", Tabs: []view.DisplayTab{
			{Title: "Visible", Blocks: []view.DisplayBlock{{Kind: "text", Text: "quiet"}}},
			{Title: "Hidden", Blocks: card.Blocks},
		}}}
		m.openPluginView(&view.PluginView{Container: "modal", Title: "Tabs", Blocks: blocks})
		cmd := m.ensureTick()
		mustContain(t, m, "quiet")
		if cmd != nil {
			_, next := m.Update(cmd())
			require.That(t, next == nil, "hidden timers kept ticking")
		}
		require.That(t, m.ensureTick() == nil)
	})
	noQueuedRequest(t, d)
}

func TestPluginTimerFinishedIdle(t *testing.T) {
	m, _ := wideFixture(t)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().Add(-12 * time.Second)
		m.openPluginView(&view.PluginView{Container: "modal", Title: "Time", Blocks: timerCard(start).Blocks})
		mustContain(t, m, "plain  12s")
		pending := m.ensureTick()
		require.That(t, pending != nil)

		card := timerCard(start)
		for _, row := range card.Blocks[0].Rows {
			row.Timer.FinishedAt = row.Timer.StartedAt + 17000
		}
		m.pop(m.top())
		m.openPluginView(&view.PluginView{Container: "modal", Title: "Time", Blocks: card.Blocks})
		before := screen(m)
		require.That(t, strings.Count(before, "17s") == 2)
		_, next := m.Update(pending())
		after := screen(m)
		require.That(t, next == nil && m.ensureTick() == nil && after == before, "finished rows still ticking or changed output")
	})
}
