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
	c := actionCard("run", 2)
	rows := c.Blocks[0].Rows
	rows[0].Action = nil
	for i, name := range []string{"plain", "action"} {
		rows[i].Spans = []view.PluginSpan{{Text: name}}
		rows[i].Timer = &view.DisplayTimer{StartedAt: start.Add(-time.Duration(i) * time.Minute).UnixMilli()}
	}
	return c
}

func TestPluginTimerClock(t *testing.T) {
	t.Parallel()
	for _, surface := range []string{"dashboard", "sidebar", "modal"} {
		t.Run(surface, func(t *testing.T) {
			m, d := wideFixture(t)
			hideAllDashboardWidgets(m)
			m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{{Kind: "card", ID: "todo.tasks", Title: "Todo"}}})
			synctest.Test(t, func(t *testing.T) {
				m.skew = 37*time.Second + 250*time.Millisecond
				card := timerCard(time.Now().Add(25 * time.Second))
				switch surface {
				case "dashboard":
					m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{card}}
				case "sidebar":
					m.workspace = &daemonScope{key: "other", skew: m.skew, info: proto.DaemonInfo{PluginSidebar: []view.PluginCard{card}}}
					m.watches["other"] = &daemonWatch{conn: m.conn, online: true}
					m.skew = -time.Hour
				case "modal":
					require.That(t, m.openPluginView(m.cur, &view.PluginView{Container: "modal", Title: "Time", Blocks: card.Blocks}, false))
				}
				// Update arms the next tick before Bubble Tea calls View.
				ok, delay := m.needsTick(time.Now())
				if !ok || delay != 750*time.Millisecond {
					t.Errorf("first tick = %v, %v", ok, delay)
				}
				cmd := m.ensureTick()
				require.That(t, cmd != nil)
				mustContain(t, m, "plain  12s", "action 1m12s")
				_, next := m.Update(cmd())
				mustContain(t, m, "plain  13s", "action 1m13s")
				require.That(t, next != nil)
				// Only a clock command, not a batch with subscription or read work.
				_, ok = next().(tickMsg)
				require.That(t, ok)
				mustContain(t, m, "plain  14s", "action 1m14s")
			})
			noQueuedRequest(t, d)
		})
	}
}

func TestPluginTimerNamedInspector(t *testing.T) {
	t.Parallel()
	m, d, tb := toolViewSession(t, 52, 21)
	card := timerCard(time.Date(2000, 1, 1, 0, 0, 25, 0, time.UTC)) // synctest epoch + 25s
	d.on(proto.MethodSessionToolView, fixedReply(proto.ToolViewResult{Open: view.PluginView{Container: "inspector", Title: "Report", Blocks: card.Blocks}}, nil))
	press(t, m, key(tea.KeyF7), key(tea.KeyEnter))
	onlyToolView(t, d, tb, "w", "target-0")
	synctest.Test(t, func(t *testing.T) {
		m.skew = 37 * time.Second
		// The named view, not a busy parent session, must drive the clock.
		m.running, tb.snapshot.Meta.Busy, tb.scrollbarUntil = nil, false, time.Time{}
		mustContain(t, m, "plain  12s", "action 1m12s")
		cmd := m.ensureTick()
		require.That(t, cmd != nil)
		_, next := m.Update(cmd())
		mustContain(t, m, "plain  13s", "action 1m13s")
		require.That(t, next != nil && m.namedPane().named.pending == 0)
	})
	noQueuedRequest(t, d)
}

func TestPluginTimerBrowser(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	synctest.Test(t, func(t *testing.T) {
		m.skew = 37 * time.Second
		start := time.Now().Add(25 * time.Second)
		card := timerCard(start)
		row := view.DisplayRow{Spans: []view.PluginSpan{{Text: "job"}}, Collapsed: true,
			Timer: &view.DisplayTimer{StartedAt: start.Add(-5 * time.Second).UnixMilli()}, Blocks: card.Blocks}
		doc := view.PluginView{Container: "modal", Title: "Report", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}}
		require.That(t, m.openPluginView(m.cur, &doc, false))
		mustContain(t, m, "job  17s", "plain  12s")
		m.skew += time.Second
		mustContain(t, m, "job  18s", "plain  13s")
	})
	noQueuedRequest(t, d)
}

func TestPluginTimerHiddenBranchStops(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	hideAllDashboardWidgets(m)
	m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{{Kind: "card", ID: "todo.tasks", Title: "Todo"}}})
	synctest.Test(t, func(t *testing.T) {
		card := timerCard(time.Now())
		card.Blocks = []view.DisplayBlock{{Kind: "tabs", Tabs: []view.DisplayTab{
			{Title: "Visible", Blocks: []view.DisplayBlock{{Kind: "text", Text: "quiet"}}},
			{Title: "Hidden", Blocks: card.Blocks},
		}}}
		m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{card}}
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
	t.Parallel()
	m, _ := wideFixture(t)
	hideAllDashboardWidgets(m)
	m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{{Kind: "card", ID: "todo.tasks", Title: "Todo"}}})
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().Add(-12 * time.Second)
		m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{timerCard(start)}}
		mustContain(t, m, "plain  12s")
		pending := m.ensureTick()
		require.That(t, pending != nil)

		card := timerCard(start)
		for _, row := range card.Blocks[0].Rows {
			row.Timer.FinishedAt = row.Timer.StartedAt + 17000
		}
		m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{card}}
		before := screen(m)
		require.That(t, strings.Count(before, "17s") == 2)
		_, next := m.Update(pending())
		after := screen(m)
		require.That(t, next == nil && m.ensureTick() == nil && after == before, "finished rows still ticking or changed output")
	})
}
