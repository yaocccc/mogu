package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func toolReply(title, text string, recording *view.DisplayOpen) proto.ToolViewResult {
	return proto.ToolViewResult{Open: view.PluginView{Container: "inspector", Title: title, Blocks: []view.DisplayBlock{{Kind: "text", Text: text}}}, Transcript: recording}
}

func onlyToolView(t *testing.T, d *fakeDaemon, tb *tab, item, target string) {
	t.Helper()
	fs := queued(d)
	require.Thatf(t, len(fs) == 1 && fs[0].Method == proto.MethodSessionToolView, "requests: %+v", fs)
	p, err := decode[proto.ToolViewParams](fs[0].Params)
	require.Thatf(t, err == nil && p.BindingEpoch != nil && *p.BindingEpoch == tb.epoch && p.Session == tb.session && p.Item == item && p.Target == target, "toolView: %+v", p)
}

func onlyRecording(t *testing.T, d *fakeDaemon, tb *tab, id string, task int, rev uint64) {
	t.Helper()
	fs := queued(d)
	require.Thatf(t, len(fs) == 1 && fs[0].Method == proto.MethodSessionWorkerTranscript, "recording requests: %d", len(fs))
	p, err := decode[proto.WorkerTranscriptParams](fs[0].Params)
	require.Thatf(t, err == nil && p.Session == tb.session && p.ToolID == id && p.ID == "" && p.Task != nil && *p.Task == task && p.Revision == rev && p.BindingEpoch != nil && *p.BindingEpoch == tb.epoch, "recording: %+v", p)
}

func TestToolViewReconnect(t *testing.T) {
	for _, tc := range []string{"named", "live", "restart", "pending"} {
		t.Run(tc, func(t *testing.T) {
			m, d, tb, s := childSession(t, 52, 26)
			tb.logicalID, tb.snapshot.Meta.LogicalID = "L", "L"
			tb.epoch, tb.snapshot.Meta.BindingEpoch = 5, 5
			x, y := taskRowCell(t, m)
			clickDrain(t, m, x, y)
			onlyToolView(t, d, tb, "w", "target-0")
			var tick childPollMsg
			w := m.inspector.child
			if tc != "named" {
				s.then(reply(proto.WorkerTranscript{Revision: 7, Items: childItems(1), Busy: true}))
				press(t, m, key(tea.KeyF8))
				onlyRecording(t, d, tb, "call-w", 0, 0)
				w = m.inspector.child
				require.That(t, m.ensureChildPoll() != nil)
				tick = childPollMsg{w.gen}
				if tc == "pending" {
					require.That(t, m.childPoll(tick) != nil && w.pending)
				}
			}
			n := m.namedPane().named
			// Hold a refresh from the old connection across reattachment.
			card := childTool()
			card.ToolID = "call-w"
			tb.snapshot.Items = []view.Item{card}
			n.last = time.Now()
			require.That(t, m.syncNamedTool() != nil && n.timer != 0)
			timer := namedRefresh(n.timer)
			if tc == "pending" {
				n.last = time.Time{}
				require.That(t, m.refreshNamed(timer) != nil && n.pending != 0)
			}
			m.dropConnection()
			drain(t, m, m.update(timer))
			require.That(t, m.inspectorOpen() && n.reconnect && n.pending == 0 && n.timer == 0 && n.recording == nil, "lost disconnected reader or kept its grant")
			if w != nil {
				mustContain(t, m, "CHILD_REPLY_0")
				require.That(t, !w.pending && !w.ticking && m.ensureChildPoll() == nil)
			} else {
				mustContain(t, m, "Cards ported")
				mustNotContain(t, m, "完整记录")
			}
			drain(t, m, m.update(tick))
			noQueuedRequest(t, d)
			snap := snapshot("new")
			snap.Meta.LogicalID, snap.Meta.BindingEpoch = "L", 5
			snap.Meta.Actions.WorkerTranscript = true
			card.Display.Blocks[0].Rows[0].Action.ID = "fresh"
			snap.Items = []view.Item{card}
			d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: snap.Meta.SessionInfo}, nil))
			d.on(proto.MethodSessionSubscribe, fixedReply(snap, nil))
			d.on(proto.MethodSessionToolView, fixedReply(toolReply("New", "FRESH_BODY", &view.DisplayOpen{Kind: "subsession"}), nil))
			c, info, err := m.dial(t.Context())
			require.NoError(t, err)
			defer c.Close()
			if tc == "restart" {
				info.StartedAt++
			}
			cmd := m.update(retryMsg{gen: m.generation, c: c, info: info})
			require.That(t, !tb.ready && m.inspectorOpen() && m.ensureChildPoll() == nil)
			drain(t, m, m.update(tick))
			noQueuedRequest(t, d)
			drain(t, m, cmd)
			opened, subscribed, models := false, false, false
			for _, f := range queued(d) {
				switch f.Method {
				case proto.MethodSessionOpen:
					open, err := decode[proto.SessionOpenParams](f.Params)
					require.That(t, err == nil && !opened && open.LogicalID == "L" && open.File == "", open, err)
					opened = true
				case proto.MethodSessionSubscribe:
					sub, err := decode[proto.SessionRef](f.Params)
					require.That(t, err == nil && opened && !subscribed && sub.Session == "new" && sub.ToolDisplay && sub.MaxBytes > 0, sub, err)
					subscribed = true
				case proto.MethodSessionCommands, proto.MethodSessionModels:
					ref, err := decode[proto.SessionRef](f.Params)
					require.That(t, err == nil && subscribed && ref.Session == "new", f.Method, ref, err)
					if f.Method == proto.MethodSessionModels {
						require.That(t, !models)
						models = true
					}
				default:
					checkStartupRead(t, f.Method)
				}
			}
			require.That(t, subscribed && models && tb.ready && tb.session == "new", subscribed, models, tb.session)
			// drain drives receive directly. Run the post-message reconciliation
			// that Model.update also runs after a real wireMsg.
			cmd = m.syncNamedTool()
			require.That(t, cmd != nil && n.pending != 0 && !n.reconnect)
			require.That(t, cmd() == nil)
			onlyToolView(t, d, tb, "w", "fresh")
			drain(t, m, m.update(tick))
			noQueuedRequest(t, d)
			s.then(reply(proto.WorkerTranscript{Revision: 8, Items: childItems(2), Busy: true}))
			drain(t, m, nextToolReply(t, m))
			if w != nil {
				rev := uint64(7)
				if tc == "restart" {
					rev = 0
				}
				onlyRecording(t, d, tb, "call-w", 0, rev)
				mustContain(t, m, "CHILD_REPLY_1")
				require.That(t, m.inspector.child == w && !w.halted && !w.pending && m.ensureChildPoll() != nil)
				drain(t, m, m.update(tick))
				noQueuedRequest(t, d)
				press(t, m, key(tea.KeyEscape))
			}
			dismissToast(t, m)
			mustContain(t, m, "FRESH_BODY", "完整记录")
			drain(t, m, m.update(timer))
			noQueuedRequest(t, d)
		})
	}
}

func nextToolReply(t *testing.T, m *Model) tea.Cmd {
	t.Helper()
	select {
	case msg := <-m.conn.Events():
		return m.update(wireMsg{gen: m.generation, Message: msg})
	case <-time.After(2 * time.Second):
		t.Fatal("missing tool reply")
	}
	return nil
}

func TestToolViewInflight(t *testing.T) {
	for _, mode := range []string{"success", "changed", "failure"} {
		t.Run(mode, func(t *testing.T) {
			m, d, tb, _ := childSession(t, 52, 24)
			if mode == "failure" {
				d.on(proto.MethodSessionToolView, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Message: "failed"}))
			}
			press(t, m, key(tea.KeyF7))
			cmd := m.update(key(tea.KeyEnter))
			require.That(t, cmd != nil && cmd() == nil)
			onlyToolView(t, d, tb, "w", "target-0")
			n := m.inspector.named
			target := "target-0"
			if mode == "changed" {
				target = "different"
			}
			replace := func() {
				item := childTool()
				item.ToolID = "call-w"
				item.Display.Blocks[0].Rows[0].Action.ID = target
				tb.snapshot.Items = []view.Item{item}
				tb.dirty = true
				require.That(t, m.syncNamedTool() == nil, "parallel refresh")
			}
			for range 5 {
				replace()
			}
			n.last = time.Now()
			refresh := nextToolReply(t, m)
			if mode == "failure" {
				drain(t, m, refresh)
				require.That(t, !m.canReadRecording())
				noQueuedRequest(t, d)
				return
			}
			require.That(t, n.timer != 0 && n.pending == 0 && refresh != nil)
			for range 5 {
				replace()
			}
			if mode == "success" {
				mustContain(t, m, "Cards ported", "完整记录")
			} else {
				mustNotContain(t, m, "Cards ported", "完整记录")
			}
			n.last = time.Time{}
			follow := m.update(namedRefresh(n.timer))
			require.That(t, follow != nil && follow() == nil)
			onlyToolView(t, d, tb, "w", target)
			if mode == "success" {
				mustContain(t, m, "完整记录")
			}
			drain(t, m, nextToolReply(t, m))
			mustContain(t, m, "Cards ported", "完整记录")
			noQueuedRequest(t, d)
		})
	}
}

func showToolSummary(t *testing.T, m *Model, d *fakeDaemon) {
	t.Helper()
	tb := m.cur
	m.info.PluginWidgets = summaryWidgets()
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(tb.snapshot.Revision, strings.Repeat("note\n", 10)), nil))
	drain(t, m, m.openSummary())
	summaryRequest(t, d, tb.session, tb.epoch)
	mustContain(t, m, "note")
}

func TestToolViewSummaryFocus(t *testing.T) {
	for _, width := range []int{36, 80} {
		t.Run(itoa(width), func(t *testing.T) {
			m, d, tb, _ := childSession(t, width, 24)
			showToolSummary(t, m, d)
			press(t, m, key(tea.KeyF7))
			if width > 36 {
				mustContain(t, m, "▶", "Port cards")
				m.update(tea.WindowSizeMsg{Width: 36, Height: 24})
			}
			mustNotContain(t, m, "▶", "Port cards", "Check widths")
			if m.toolFocus.item != "" {
				t.Error("covered task retained keyboard focus")
			}
			press(t, m, key(tea.KeyEnter))
			noQueuedRequest(t, d)

			toggleSummary(t, m)
			mustContain(t, m, "Port cards")
			press(t, m, key(tea.KeyF7))
			mustContain(t, m, "▶")
			press(t, m, key(tea.KeyEnter))
			onlyToolView(t, d, tb, "w", "target-0")
		})
	}
}

func TestToolViewSummaryWideFocus(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d, _, _ := childSession(t, 300, 24)
		m.opts.SidebarRight = right
		showToolSummary(t, m, d)
		before := rowsOf(m)
		press(t, m, key(tea.KeyF7))
		_, y := cellOf(t, m, "▶")
		g := m.lay.summary
		x := m.lay.mainX + g.x
		want := ansi.Cut(before[y], x, x+g.w)
		require.That(t, strings.Contains(want, "│"), want)
		got := ansi.Cut(rowsOf(m)[y], x, x+g.w)
		require.Thatf(t, got == want, "summary on focused row: got %q, want %q", got, want)
	})
}

func TestToolViewSummaryPartial(t *testing.T) {
	for _, tc := range []struct{ visible, target string }{
		{"Check widths", "target-1"},
		{"continued", "target-0"},
	} {
		t.Run(tc.visible, func(t *testing.T) {
			m, d, tb, _ := childSession(t, 36, 19)
			if tc.visible == "continued" {
				item := childTool()
				item.ToolID = "call-w"
				item.Display.Blocks[0].Rows[0].Blocks = []view.DisplayBlock{{Kind: "text", Text: "continued"}}
				tb.snapshot.Items[1], tb.dirty = item, true
			}
			showToolSummary(t, m, d)
			mustNotContain(t, m, "Port cards")
			_, y := cellOf(t, m, tc.visible)
			press(t, m, key(tea.KeyF7))
			_, focusY := cellOf(t, m, "▶")
			require.That(t, focusY == y, "focus missed first visible task row")
			press(t, m, key(tea.KeyEnter))
			onlyToolView(t, d, tb, "w", tc.target)
		})
	}
}

func TestToolViewFocusExpired(t *testing.T) {
	for _, mode := range []string{"gone", "changed", "offscreen", "duplicate", "paste", "logical"} {
		t.Run(mode, func(t *testing.T) {
			m, d, tb, _ := childSession(t, 160, 24)
			tb.editor.SetValue("draft")
			press(t, m, key(tea.KeyF7))
			require.That(t, m.toolFocus.item == "w")
			item := childTool()
			item.ToolID = "call-w"
			rows := item.Display.Blocks[0].Rows
			tb.snapshot.Items[1] = item
			switch mode {
			case "paste":
				drain(t, m, m.update(tea.PasteMsg{Content: " and more"}))
			case "logical":
				tb.logicalID = "another"
			case "gone":
				tb.snapshot.Items = nil
			case "changed":
				rows[0].Action.ID = "other"
			case "offscreen":
				tb.snapshot.Items = append(tb.snapshot.Items, childItems(40)...)
				tb.follow = true
			case "duplicate":
				rows[1].Key = "0"
			}
			tb.dirty = true
			screen(m)
			press(t, m, key(tea.KeyEnter))
			fs := queued(d)
			require.Thatf(t, len(fs) == 1 && fs[0].Method == proto.MethodSessionSubmit, "expired focus captured draft; requests: %d", len(fs))
		})
	}
}

func TestToolViewRevalidateBinding(t *testing.T) {
	for _, mode := range []string{"epoch", "logical", "handle", "daemon", "plugin", "tool", "parent", "row", "duplicate", "no logical proof", "file alone"} {
		t.Run(mode, func(t *testing.T) {
			m, d, tb, _ := childSession(t, 160, 26)
			if mode == "file alone" {
				tb.logicalID, tb.snapshot.Meta.LogicalID = "", ""
				require.That(t, tb.file != "" && tb.file == tb.snapshot.Meta.File)
			}
			x, y := taskRowCell(t, m)
			clickDrain(t, m, x, y)
			onlyToolView(t, d, tb, "w", "target-0")
			n := m.inspector.named
			item := childTool()
			item.ToolID = "call-w"
			tb.snapshot.Items = []view.Item{item}
			n.last = time.Time{}
			// The old request can settle after a new snapshot takes its place.
			require.That(t, m.syncNamedTool() != nil)
			stale := request{tab: tb.id, session: tb.session, version: n.pending}
			switch mode {
			case "epoch":
				tb.epoch++
			case "logical":
				tb.logicalID = "another"
			case "handle":
				tb.session = "another"
			case "daemon":
				m.daemonURL = "ws://different.invalid"
			case "plugin":
				item.Display.Plugin = "another"
			case "tool":
				tb.snapshot.Items[0].ToolID = "another"
			case "parent":
				tb.snapshot.Items[0].ID = "another"
			case "row":
				item.Display.Blocks[0].Rows[0].Key = "changed"
			case "duplicate":
				tb.snapshot.Items = append(tb.snapshot.Items, item)
			case "file alone":
				m.childDisconnected()
			case "no logical proof":
				m.childDisconnected()
				tb.session, tb.snapshot.Meta.Session = "other", "other"
				tb.snapshot.Meta.LogicalID = ""
			}
			drain(t, m, m.syncNamedTool())
			require.That(t, !m.inspectorOpen(), "retained a different identity")
			drain(t, m, m.namedReady(stale, toolReply("Late", "STALE", nil)))
			require.That(t, !m.inspectorOpen())
			noQueuedRequest(t, d)
		})
	}
}

func TestToolViewFoldReadAndBack(t *testing.T) {
	m, d, tb, s := childSession(t, 50, 23)
	tb.editor.SetValue("draft")
	answer := func(text string) {
		result := toolReply("Report", "", &view.DisplayOpen{Kind: "subsession", Task: 25})
		result.Open.Blocks = []view.DisplayBlock{{Kind: "section", Key: "saved", Label: "Saved", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: text}}}}
		d.on(proto.MethodSessionToolView, fixedReply(result, nil))
	}
	answer("REPORT_V1")
	// The same task moves to another row. Neither click nor refresh may use its position.
	press(t, m, key(tea.KeyF7), key(tea.KeyF7), key(tea.KeyEnter))
	onlyToolView(t, d, tb, "w", "target-1")
	mustContain(t, m, "Saved")
	mustNotContain(t, m, "REPORT_V1")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "REPORT_V1")
	noQueuedRequest(t, d)
	s.then(reply(proto.WorkerTranscript{Revision: 3, Busy: true, Items: childItems(1)}))
	x, y := cellOf(t, m, "完整记录")
	clickDrain(t, m, x, y)
	onlyRecording(t, d, tb, "call-w", 25, 0)
	w := m.inspector.child
	require.That(t, m.ensureChildPoll() != nil)
	card := childTool()
	card.ToolID = "call-w"
	rows := card.Display.Blocks[0].Rows
	rows[0], rows[1] = rows[1], rows[0]
	answer("REPORT_V2")
	replaceToolItems(t, m, []view.Item{card})
	onlyToolView(t, d, tb, "w", "target-1")
	require.That(t, w.ticking && !w.pending && m.inspector.child == w)
	drain(t, m, m.update(childPollMsg{w.gen}))
	onlyRecording(t, d, tb, "call-w", 25, 3)
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "REPORT_V2")
	mustNotContain(t, m, "REPORT_V1")
	press(t, m, key(tea.KeyEnter))
	mustNotContain(t, m, "REPORT_V2")
	press(t, m, key(tea.KeyEscape))
	require.That(t, tb.editor.Value() == "draft" && !m.inspectorOpen() && m.ensureChildPoll() == nil)
	noQueuedRequest(t, d)
}

func TestToolViewUnavailable(t *testing.T) {
	for _, mode := range []string{"empty", "source", "duplicate", "blank", "missing parent", "no recording"} {
		t.Run(mode, func(t *testing.T) {
			m, d, tb, _ := childSession(t, 50, 20)
			item := resolvedItem()
			row := item.Display.Blocks[0].Rows[0]
			switch mode {
			case "empty":
				item.ToolID = ""
			case "source":
				item.Source = "different"
			case "duplicate":
				item.Display.Blocks = append(item.Display.Blocks, view.DisplayBlock{Kind: "button", Key: row.Key, Action: &view.DisplayAction{ID: "other", Label: "Other"}})
			case "blank":
				row.Action.ID = " "
			case "missing parent":
				item.ID = ""
			case "no recording":
				d.on(proto.MethodSessionToolView, fixedReply(toolReply("Read", "No log", nil), nil))
			}
			tb.snapshot.Items, tb.dirty = []view.Item{item}, true
			mustContain(t, m, "ROW")
			press(t, m, key(tea.KeyF7))
			if mode == "duplicate" || mode == "blank" || mode == "missing parent" {
				require.That(t, m.toolFocus.item == "", "focused an invalid control")
				x, y := cellOf(t, m, "ROW")
				clickDrain(t, m, x, y)
				require.That(t, !m.inspectorOpen())
			} else {
				press(t, m, key(tea.KeyEnter))
				onlyToolView(t, d, tb, item.ID, "target-0")
				require.That(t, m.inspectorFullscreen() && m.inspector.plugin != nil)
			}
			if mode == "source" {
				mustContain(t, m, "完整记录")
				press(t, m, key(tea.KeyF8))
				mustContain(t, m, "只有父会话运行时才能读取记录", "Cards ported")
				require.That(t, m.ensureChildPoll() == nil)
			} else {
				mustNotContain(t, m, "完整记录")
				press(t, m, key(tea.KeyF8))
				require.That(t, m.inspector.child == nil)
			}
			noQueuedRequest(t, d)
		})
	}
}

// Exercise the same snapshot replacement and reply sequence as the live UI.
func replaceToolItems(t *testing.T, m *Model, items []view.Item) {
	t.Helper()
	tb := m.cur
	patch := proto.Patch{Session: tb.session, Revision: tb.snapshot.Revision + 1, Items: &proto.ItemsPatch{Items: items}}
	msg := wireMsg{gen: m.generation}
	msg.Event, msg.Data = proto.EventSessionPatch, raw(patch)
	drain(t, m, m.update(msg))
}

func refreshToolPanel(t *testing.T, m *Model, d *fakeDaemon, result proto.ToolViewResult) {
	t.Helper()
	tb := m.cur
	m.namedPane().named.last = time.Time{}
	d.on(proto.MethodSessionToolView, fixedReply(result, nil))
	replaceToolItems(t, m, tb.snapshot.Items)
	onlyToolView(t, d, tb, "w", "target-0")
}

func TestToolViewRefreshBrowser(t *testing.T) {
	m, d, tb, _ := childSession(t, 52, 21)
	page := func(keys, version string) proto.ToolViewResult {
		var rows []view.DisplayRow
		for _, k := range keys {
			body := "START_" + string(k) + strings.Repeat("\nline", 40) + "\nEND_" + string(k) + version
			rows = append(rows, reportRow("entry "+string(k), "", []view.DisplayBlock{{Kind: "text", Text: body}}))
		}
		list := view.DisplayTab{Key: "log", Title: "Log " + version, Blocks: []view.DisplayBlock{{Kind: "list", Rows: rows}}}
		other := view.DisplayTab{Key: "intro", Title: "Intro", Blocks: []view.DisplayBlock{{Kind: "text", Text: "INTRO_BODY"}}}
		tabs := []view.DisplayTab{other, list}
		if version != "1" {
			tabs[0], tabs[1] = list, other
		}
		return proto.ToolViewResult{Open: view.PluginView{Container: "inspector", Title: "Report", Blocks: []view.DisplayBlock{{Kind: "tabs", Tabs: tabs}}}}
	}
	d.on(proto.MethodSessionToolView, fixedReply(page("abcde", "1"), nil))
	press(t, m, key(tea.KeyF7), key(tea.KeyEnter))
	onlyToolView(t, d, tb, "w", "target-0")
	mustContain(t, m, "INTRO_BODY")
	press(t, m, key(tea.KeyTab), key(tea.KeyDown), key(tea.KeyDown))
	mustContain(t, m, "▎ entry c")
	typeText(t, m, "/ent")
	refreshToolPanel(t, m, d, page("bcdef", "2"))
	mustContain(t, m, "5/5", "ent", "Log 2")
	typeText(t, m, "ry e")
	mustContain(t, m, "1/5", "▎ entry e")
	press(t, m, key(tea.KeyBackspace), key(tea.KeyBackspace), key(tea.KeyEnter))
	mustContain(t, m, "5/5")
	x, y := cellOf(t, m, "entry e")
	clickDrain(t, m, x, y)
	mustContain(t, m, "START_e", "返回")
	press(t, m, key(tea.KeyEnd))
	mustContain(t, m, "END_e2")
	refreshToolPanel(t, m, d, page("fedcb", "3"))
	mustContain(t, m, "END_e3", "5/5", "返回")
	mustNotContain(t, m, "START_e", "END_e2")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "▎ entry e", "5/5")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "▎ entry c")
	mustNotContain(t, m, "5/5")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "START_c")
	refreshToolPanel(t, m, d, page("fcced", "4"))
	mustContain(t, m, "▎ entry f")
	mustNotContain(t, m, "START_c", "返回")
	noQueuedRequest(t, d)
}

func TestToolViewRefreshLocalFolds(t *testing.T) {
	for _, keys := range []string{"stable", "missing", "duplicate", "became duplicate", "was duplicate"} {
		t.Run(keys, func(t *testing.T) {
			m, d, tb, _ := childSession(t, 52, 24)
			page := func(replace bool) proto.ToolViewResult {
				a := reportRow("First", "", []view.DisplayBlock{{Kind: "text", Text: "FIRST_BODY"}})
				b := reportRow("Second", "", []view.DisplayBlock{{Kind: "text", Text: "SECOND_BODY"}})
				switch {
				case keys == "missing":
					a.Key, b.Key = "", ""
				case keys == "duplicate" || keys == "became duplicate" && replace || keys == "was duplicate" && !replace:
					b.Key = a.Key
				}
				if replace {
					a, b = b, a
				}
				result := toolReply("Report", "", nil)
				result.Open.Blocks = []view.DisplayBlock{{Kind: "section", Label: "Rows", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{a, b}}}}}
				return result
			}
			d.on(proto.MethodSessionToolView, fixedReply(page(false), nil))
			press(t, m, key(tea.KeyF7), key(tea.KeyEnter))
			onlyToolView(t, d, tb, "w", "target-0")
			mustContain(t, m, "First", "Second")
			press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
			mustContain(t, m, "FIRST_BODY")
			mustNotContain(t, m, "SECOND_BODY")
			refreshToolPanel(t, m, d, page(true))
			mustContain(t, m, "First", "Second")
			mustNotContain(t, m, "SECOND_BODY")
			if keys == "stable" {
				mustContain(t, m, "FIRST_BODY")
				press(t, m, key(tea.KeyEnter))
				mustNotContain(t, m, "FIRST_BODY", "SECOND_BODY")
			} else {
				mustNotContain(t, m, "FIRST_BODY")
			}
		})
	}
}

func TestToolViewRefreshPreviewIdentity(t *testing.T) {
	for _, mode := range []string{"stable", "missing", "duplicate", "removed"} {
		t.Run(mode, func(t *testing.T) {
			m, d, tb, _ := childSession(t, 52, 24)
			page := func(fresh bool) proto.ToolViewResult {
				row := func(name string) view.DisplayRow {
					r := reportRow(name, "", []view.DisplayBlock{{Kind: "section", Key: "body", Label: "Body", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: name + "_BODY"}}}})
					if mode == "missing" {
						r.Key = ""
					}
					if mode == "duplicate" {
						r.Key = "same"
					}
					return r
				}
				rows := []view.DisplayRow{row("Alpha"), row("Bravo"), row("Charlie")}
				if fresh {
					rows[1], rows[2] = rows[2], rows[1]
					if mode == "removed" {
						rows = rows[:2]
					}
				}
				result := toolReply("Report", "", nil)
				result.Open.Blocks = []view.DisplayBlock{{Kind: "list", Rows: rows}}
				return result
			}
			d.on(proto.MethodSessionToolView, fixedReply(page(false), nil))
			press(t, m, key(tea.KeyF7), key(tea.KeyEnter))
			onlyToolView(t, d, tb, "w", "target-0")
			mustContain(t, m, "▎ Alpha")
			press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
			mustContain(t, m, "Bravo", "Body")
			press(t, m, key(tea.KeyEnter))
			mustContain(t, m, "Bravo_BODY")
			refreshToolPanel(t, m, d, page(true))
			if mode == "stable" {
				mustContain(t, m, "Bravo_BODY", "返回")
			} else {
				mustContain(t, m, "▎ Alpha")
				mustNotContain(t, m, "返回")
				press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
				mustContain(t, m, "Charlie", "Body")
				mustNotContain(t, m, "Charlie_BODY")
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestToolViewEmptyRecording(t *testing.T) {
	m, d, tb, s := childSession(t, 52, 24)
	result := toolReply("Empty", "", &view.DisplayOpen{Kind: "subsession", Task: 2})
	result.Open.Blocks = []view.DisplayBlock{}
	d.on(proto.MethodSessionToolView, fixedReply(result, nil))
	press(t, m, key(tea.KeyF7), key(tea.KeyEnter))
	onlyToolView(t, d, tb, "w", "target-0")
	mustContain(t, m, "Empty", "暂无内容", "完整记录")
	s.then(reply(proto.WorkerTranscript{Ended: true, Items: childItems(1)}))
	press(t, m, key(tea.KeyF8))
	onlyRecording(t, d, tb, "call-w", 2, 0)
	mustContain(t, m, "CHILD_REPLY_0")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "Empty", "暂无内容", "完整记录")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "MAIN_PROMPT")
	noQueuedRequest(t, d)
}

func TestToolViewIdleAndActivation(t *testing.T) {
	m, d, tb, _ := childSession(t, 52, 24)
	press(t, m, key(tea.KeyF7), key(tea.KeyEnter))
	onlyToolView(t, d, tb, "w", "target-0")
	mustContain(t, m, "完整记录")
	// Simulate an unpublished replacement. Idle UI messages must not
	// reconcile it; activation must independently reject the stale grant.
	tb.snapshot.Items[1].Display.Blocks[0].Rows[0].Action.ID = "other"
	drain(t, m, m.update(tickMsg{}))
	drain(t, m, m.update(tea.MouseMotionMsg{X: 3, Y: m.height - 1}))
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyF8))
	require.That(t, m.inspector.child == nil)
	noQueuedRequest(t, d)
}

func TestToolViewExplicitRecording(t *testing.T) {
	m, d, tb, script := childSession(t, 52, 28)
	item := childTool()
	item.ToolID = "other-id"
	item.ToolSummary = true
	item.Display.Blocks[0].Rows = []view.DisplayRow{{Key: "0", Action: &view.DisplayAction{ID: "opaque", Label: "Inspect"}, Spans: []view.PluginSpan{{Text: "TASK_ROW"}}}}
	tb.snapshot.Items = []view.Item{item}
	tb.dirty = true
	tb.expanded = false
	d.on(proto.MethodSessionToolView, func(proto.Frame) (any, *proto.Error) {
		return toolReply("Task", "RESULT_BODY", &view.DisplayOpen{Kind: "subsession", Task: 0}), nil
	})
	script.then(reply(proto.WorkerTranscript{Ended: true, Items: childItems(1)}))
	mustContain(t, m, "TASK_ROW")
	press(t, m, key(tea.KeyF7), key(tea.KeyEnter))
	onlyToolView(t, d, tb, item.ID, "opaque")
	mustContain(t, m, "RESULT_BODY", "完整记录")
	press(t, m, key(tea.KeyF8))
	onlyRecording(t, d, tb, item.ToolID, 0, 0)
	mustContain(t, m, "CHILD_REPLY_0")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "RESULT_BODY")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "TASK_ROW")
	noQueuedRequest(t, d)
}
