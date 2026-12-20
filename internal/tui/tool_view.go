package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Only the open inspector owns a read. The key survives a new projection;
// the opaque action does not. Never derive either from a row position.
type namedToolView struct {
	toolOrigin
	key, target                string
	session, logicalID, daemon string
	epoch                      uint64
	display                    *view.ToolDisplay // a replacement dirties the next read, not the current grant
	pending, timer             uint64
	last                       time.Time
	reconnect                  bool
	allowRecording             bool // retired on revocation, even during an inspector read
	recording                  *view.DisplayOpen
}

type namedRefresh uint64

type toolOrigin struct {
	plugin, toolID, toolName, source string
}

func originOf(it *view.Item) toolOrigin {
	return toolOrigin{it.Display.Plugin, it.ToolID, it.ToolName, it.Source}
}

type toolCardFocus struct {
	tab, row           int
	item, key, target  string
	session, logicalID string
	epoch              uint64
	origin             toolOrigin
}

// Reject ambiguous keys, including a collision between a button and a row.
func toolAction(blocks []view.DisplayBlock, key string) string {
	var target string
	n := 0
	match := func(k string, a *view.DisplayAction) {
		if k == key && a != nil {
			n++
			target = a.ID
		}
	}
	var walk func([]view.DisplayBlock)
	walk = func(bs []view.DisplayBlock) {
		for _, b := range bs {
			switch b.Kind {
			case "button":
				match(b.Key, b.Action)
			case "list":
				for _, r := range b.Rows {
					match(r.Key, r.Action)
					walk(r.Blocks)
				}
			case "section":
				walk(b.Blocks)
			case "tabs":
				for _, tab := range b.Tabs {
					walk(tab.Blocks)
				}
			}
		}
	}
	walk(blocks)
	if n != 1 || strings.TrimSpace(key) == "" || strings.TrimSpace(target) == "" {
		return ""
	}
	return target
}

func (m *Model) namedPane() *toolInspector {
	for p := &m.inspector; p != nil; p = p.parent {
		if p.named != nil {
			return p
		}
	}
	return nil
}

// Raw details also support synthetic history markers. A daemon read must
// instead name exactly one actual parent in the subscribed snapshot.
func namedParent(t *tab, id string) *view.Item {
	if id == "" {
		return nil
	}
	var found *view.Item
	for i := range t.snapshot.Items {
		it := &t.snapshot.Items[i]
		if it.ID != id {
			continue
		}
		if found != nil || !render.IsTool(it.Role) || it.Display == nil || strings.TrimSpace(it.Display.Plugin) == "" || it.DeferredBytes > 0 && !deferredCard(it) {
			return nil
		}
		found = it
	}
	return found
}

func (m *Model) toolControl(t *tab, b render.Block) *view.Item {
	if t == nil || t != m.cur || !t.ready || m.conn == nil || t.session == "" || b.InspectorTarget == "" {
		return nil
	}
	it := namedParent(t, b.InspectorParent)
	if it == nil || toolAction(it.Display.Blocks, b.InspectorTask) != b.InspectorTarget {
		return nil
	}
	return it
}

func (m *Model) openNamedTool(t *tab, b render.Block) tea.Cmd {
	it := m.toolControl(t, b)
	if it == nil {
		return nil
	}
	if p := m.namedPane(); p != nil && p.itemID == it.ID && p.named.key == b.InspectorTask && p.named.pending != 0 {
		return nil
	}
	n := &namedToolView{
		toolOrigin: originOf(it), key: b.InspectorTask, epoch: t.epoch,
		session: t.session, logicalID: t.logicalID, daemon: m.daemonKey(),
	}
	m.dismissFooter(t)
	m.side.tooltip = nil
	m.sel = mouseSelection{}
	m.toolFocus = toolCardFocus{}
	doc := view.PluginView{Title: line(it.ToolName), Blocks: []view.DisplayBlock{{Kind: "text", Text: m.tr("Loading…", "加载中…")}}}
	popup := m.pluginViewPopup(t, &doc, false)
	popup.panel.focused = true
	m.inspector = toolInspector{tabID: t.id, itemID: it.ID, task: n.key, named: n, plugin: popup, title: popup.title}
	t.dirty = true
	return m.readNamed(&m.inspector, it.Display, b.InspectorTarget)
}

func (m *Model) readNamed(p *toolInspector, d *view.ToolDisplay, target string) tea.Cmd {
	n := p.named
	m.childGen++
	n.pending, n.timer, n.last = m.childGen, 0, time.Now()
	n.display, n.target = d, target
	n.allowRecording = m.cur.actions().WorkerTranscript
	return m.call(request{method: proto.MethodSessionToolView, session: n.session, tab: p.tabID, version: n.pending}, proto.ToolViewParams{Session: n.session, BindingEpoch: &n.epoch, Item: p.itemID, Target: target})
}

func (m *Model) currentNamed(p *toolInspector) (*view.ToolDisplay, string) {
	t, n := m.cur, p.named
	if t == nil || t.id != p.tabID || !t.ready || t.session == "" || m.conn == nil ||
		t.epoch != n.epoch || t.logicalID != n.logicalID || m.daemonKey() != n.daemon {
		return nil, ""
	}
	if !n.reconnect && t.session != n.session {
		return nil, ""
	}
	if n.reconnect {
		meta := t.meta()
		if n.logicalID == "" || meta.Session != t.session || meta.LogicalID != n.logicalID || meta.BindingEpoch != n.epoch {
			return nil, ""
		}
	}
	it := namedParent(t, p.itemID)
	if it == nil || originOf(it) != n.toolOrigin {
		return nil, ""
	}
	return it.Display, toolAction(it.Display.Blocks, n.key)
}

// Coalesce parent replacements, not unrelated traffic or animation frames.
func (m *Model) syncNamedTool() tea.Cmd {
	p := m.namedPane()
	if p == nil {
		return nil
	}
	n := p.named
	if t := m.cur; n.reconnect && t != nil && t.id == p.tabID && !t.ready &&
		n.daemon == m.daemonKey() && n.logicalID != "" && t.logicalID == n.logicalID {
		return nil
	}
	d, target := m.currentNamed(p)
	return m.reconcileNamed(p, d, target)
}

func (m *Model) reconcileNamed(p *toolInspector, d *view.ToolDisplay, target string) tea.Cmd {
	n := p.named
	if target == "" {
		m.closeInspector()
		return nil
	}
	if n.reconnect {
		n.session = m.cur.session
		n.reconnect = false
		n.last = time.Time{}
	}
	if n.display == d && n.target == target {
		return nil
	}
	if n.target != "" && target != n.target {
		// Even an A -> B -> A transition retires the original request.
		n.recording, n.target = nil, ""
		m.pauseChildReads()
	}
	if n.pending != 0 || n.timer != 0 {
		return nil
	}
	if wait := time.Until(n.last.Add(250 * time.Millisecond)); wait > 0 {
		m.childGen++
		id := m.childGen
		n.timer = id
		return tea.Tick(wait, func(time.Time) tea.Msg { return namedRefresh(id) })
	}
	return m.readNamed(p, d, target)
}

func (m *Model) refreshNamed(id namedRefresh) tea.Cmd {
	if p := m.namedPane(); p != nil && p.named.timer == uint64(id) {
		p.named.timer = 0
		return m.syncNamedTool()
	}
	return nil
}

func (m *Model) namedReady(r request, v proto.ToolViewResult) tea.Cmd {
	p := m.namedPane()
	if p == nil || p.tabID != r.tab || p.named.pending != r.version || r.version == 0 || r.session != p.named.session {
		return nil
	}
	n := p.named
	n.pending = 0
	d, target := m.currentNamed(p)
	if d == nil || target == "" || target != n.target {
		return m.reconcileNamed(p, d, target)
	}
	doc := v.Open
	var next *popup
	if doc.Container == "inspector" && line(doc.Title) != "" && doc.Blocks != nil {
		next = m.pluginViewPopup(m.cur, &doc, false)
	}
	if next == nil {
		m.closeInspector()
		m.warn(m.tr("Tool view unavailable", "工具页面不可用"))
		return nil
	}
	next.restorePanel(p.plugin)
	p.plugin, p.title = next, next.title
	n.recording = nil
	if o := v.Transcript; n.allowRecording && m.cur.actions().WorkerTranscript && o != nil && o.Kind == "subsession" && o.Task >= 0 && strings.TrimSpace(n.toolID) != "" {
		n.recording = o
	}
	var resume tea.Cmd
	for w := range m.childPages {
		if n.recording == nil || n.recording.Task != w.open.Task {
			m.inspector = *p
			break
		}
		w.open, w.dirty = n.recording, true
		if w.halted || w.connGen != m.generation {
			w.connGen, w.session = m.generation, n.session
			w.pending, w.ticking, w.halted = false, false, false
			resume = m.requestChild(w)
		}
	}
	return tea.Batch(resume, m.reconcileNamed(p, d, target))
}

func (m *Model) canReadRecording() bool {
	return m.authorizedRecording(&m.inspector)
}

func (m *Model) authorizedRecording(p *toolInspector) bool {
	if p.named == nil || p.named.reconnect || p.named.recording == nil || m.cur == nil || !m.cur.actions().WorkerTranscript {
		return false
	}
	_, target := m.currentNamed(p)
	return target != "" && target == p.named.target
}

func (m *Model) recordingTarget(x, y int) bool {
	if y != m.height-1 || y <= 0 || !m.canReadRecording() {
		return false
	}
	left, w := m.inspectorContentBounds()
	return x >= left && x < left+min(w, ansi.StringWidth(m.tr("F8 · Full recording", "F8 · 完整记录")))
}

func (m *Model) openRecording() tea.Cmd {
	if !m.authorizedRecording(&m.inspector) {
		return nil
	}
	parent := m.inspector
	it, _, ok := m.inspectorItem(&parent)
	if !ok {
		return nil
	}
	w := m.newChildPage(m.cur, it, parent.named.recording)
	if w == nil {
		return nil
	}
	m.inspector = toolInspector{tabID: parent.tabID, itemID: parent.itemID, parent: &parent, child: w, task: parent.task, title: parent.title}
	return m.requestChild(w)
}

// A control can span multiple runs around nested rows. Offer it once,
// at its first visible line, and recheck the grant before handling Enter.
func (m *Model) toolCardChoices(t *tab) []toolCardFocus {
	if m.inspectorOpen() || t.needsLayout() || !t.ready || m.lay.fullSide || m.showDashboard(t) {
		return nil
	}
	var choices []toolCardFocus
	seen := make(map[[2]string]bool)
	for _, b := range t.doc.Blocks {
		if b.Start >= t.offset+m.lay.bodyHeight {
			break
		}
		if b.End <= t.offset || b.InspectorTask == "" {
			continue
		}
		key := [2]string{b.InspectorParent, b.InspectorTask}
		if seen[key] {
			continue
		}
		// The focus marker occupies column zero. A right-side summary can
		// leave it visible, as can the lower rows of a wrapped task.
		row, end := max(t.offset, b.Start), min(t.offset+m.lay.bodyHeight, b.End)
		for row < end && m.lay.summary.contains(0, m.lay.bodyTop+row-t.offset) {
			row++
		}
		if row >= end {
			continue
		}
		it := m.toolControl(t, b)
		if it == nil {
			continue
		}
		seen[key] = true
		choices = append(choices, toolCardFocus{
			tab: t.id, row: row, item: it.ID, key: b.InspectorTask, target: b.InspectorTarget,
			session: t.session, logicalID: t.logicalID, epoch: t.epoch, origin: originOf(it),
		})
	}
	return choices
}

func (m *Model) toolCardKey(t *tab, ch string) (tea.Cmd, bool) {
	f := m.toolFocus
	m.toolFocus = toolCardFocus{}
	if ch != "f7" && !(ch == "enter" && f.item != "" && f.tab == t.id) {
		return nil, false
	}
	choices := m.toolCardChoices(t)
	if len(choices) == 0 {
		return nil, false
	}
	i := slices.Index(choices, f)
	if ch == "enter" {
		if i < 0 {
			return nil, false
		}
		cmd := m.openNamedTool(t, render.Block{InspectorParent: f.item, InspectorTask: f.key, InspectorTarget: f.target})
		return cmd, cmd != nil
	}
	m.toolFocus = choices[(i+1)%len(choices)]
	return nil, true
}
