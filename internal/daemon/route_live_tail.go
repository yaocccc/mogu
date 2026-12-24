package daemon

import (
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/view"
)

const (
	liveTailParts = 64
	liveTailRows  = 512
	liveTailBytes = 8 << 20
)

// parts indexes one actor-owned buffer. All but the last range are sealed;
// only its final cumulative frame is rewritten on a delta. base is the
// absolute message count before the frame, even after window eviction.
type livePart struct {
	base, rows, bytes int
	turn, title       string
	through           string   // verified terminal handoff, never set by a retry start
	prompt            [32]byte // ephemeral request prompt match, not delivery evidence
	promptSeen        bool
	interrupted       bool
	scoped            bool
}

func (l *routeLive) current() *livePart { return &l.parts[len(l.parts)-1] }

func (l *routeLive) start(prefix []session.Item, stable int, private bool) {
	if l.ids == nil {
		l.ids = make(map[string]bool)
		l.native = make(map[string]string)
		l.tools = make(map[string]bool)
		l.reserveNative(nil, prefix)
	}
	if private {
		// A rejected send must not have mutated the visible buffer or its
		// temporary identities. Only verified history is shared.
		l.ids = maps.Clone(l.ids)
		l.parts = slices.Clone(l.parts)
		if l.frame != nil {
			f := *l.frame
			f.Items = slices.Clone(f.Items)
			l.frame = &f
		}
	}
	base := stable
	if l.frame != nil {
		base += l.frame.MessageCount
	}
	l.displayTurn, l.shown, l.pausePreview = "", false, false
	l.parts = append(l.parts, livePart{base: base, scoped: len(l.parts) > 0})
	if len(l.parts) > liveTailParts {
		f := driver.LiveFrame{}
		if l.frame != nil {
			f = *l.frame
		}
		l.limit(&f)
	}
}

func liveItemBytes(v session.Item) int {
	n := len(v.Source) + len(v.ID) + len(v.Role) + len(v.Text) + len(v.Thinking) +
		len(v.ToolID) + len(v.ToolName) + len(v.ToolHint) + len(v.Arguments) + len(v.Details)
	if v.Display != nil {
		n += toolDisplayApproxBytes(v.Display)
	}
	for _, image := range v.Images {
		n += len(image.Data) + len(image.MimeType)
	}
	return n
}

func pluginSpansBytes(spans []view.PluginSpan) int {
	n := 0
	for i := range spans {
		n += len(spans[i].Text) + len(spans[i].Tone)
	}
	return n
}

func displayActionBytes(a *view.DisplayAction) int {
	if a == nil {
		return 0
	}
	return len(a.ID) + len(a.Label) + len(a.Icon)
}

func displayBlocksBytes(blocks []view.DisplayBlock) int {
	n := 0
	for i := range blocks {
		b := &blocks[i]
		n += len(b.Key) + len(b.Tone) + len(b.Kind) + len(b.Label) + len(b.Text)
		n += displayActionBytes(b.Action) + pluginSpansBytes(b.Spans)
		for _, row := range b.Table {
			for _, cell := range row {
				n += len(cell)
			}
		}
		for j := range b.Tabs {
			n += len(b.Tabs[j].Key) + len(b.Tabs[j].Title) + displayBlocksBytes(b.Tabs[j].Blocks)
		}
		for j := range b.Rows {
			r := &b.Rows[j]
			n += len(r.Key) + len(r.MarkerLabel) + displayActionBytes(r.Action) +
				pluginSpansBytes(r.Spans) + pluginSpansBytes(r.Meta) +
				pluginSpansBytes(r.Marker) + pluginSpansBytes(r.Hint) +
				displayBlocksBytes(r.Blocks)
			for k := range r.Actions {
				n += displayActionBytes(&r.Actions[k])
			}
		}
		n += displayBlocksBytes(b.Blocks)
	}
	return n
}

func toolDisplayApproxBytes(d *view.ToolDisplay) int {
	return len(d.Plugin) + pluginSpansBytes(d.Title) + pluginSpansBytes(d.Badge) +
		displayBlocksBytes(d.Blocks) + displayBlocksBytes(d.Detail)
}

// The first frame may use raw IDs. Later turns need their own namespace
// even after earlier IDs are evicted; no tombstone per forgotten block.
func (l *routeLive) claim(turn, id string) string {
	if id == "" || turn == "" {
		return id
	}
	for {
		_, native := l.native[id]
		if !native && !l.ids[id] {
			l.ids[id] = true
			return id
		}
		id = turn + ":" + id
	}
}

func (l *routeLive) setFrame(in *driver.LiveFrame, stable int) {
	p := l.current()
	f := &driver.LiveFrame{MessageCount: max(0, p.base+in.MessageCount-stable)}
	if l.frame != nil {
		rows := l.frame.Items
		n := len(rows) - p.rows
		for _, v := range rows[n:] {
			delete(l.ids, v.ID)
		}
		clear(rows[n:])
		f.Items = rows[:n]
	}
	p.rows, p.turn, p.title = 0, l.displayTurn, in.Title
	p.prompt = in.PromptDigest
	p.bytes = len(p.title) + len(p.turn)
	for _, v := range in.Items {
		if p.scoped && p.turn != "" && v.ID != "" && v.ToolID == "" && v.Role != "tool" {
			v.ID = p.turn + ":" + v.ID
		}
		if v.ToolID != "" && v.HasResult {
			l.removeRunningTool(f, v.ToolID)
		}
		l.appendItem(f, p, v, p.base-stable)
	}
	l.limit(f)
}

// A result can arrive in a different retry fragment from its running
// overlay. Compact only the actor-owned rows of this unsettled execution.
func (l *routeLive) removeRunningTool(f *driver.LiveFrame, id string) {
	end := len(f.Items) - l.current().rows
	for i := len(l.parts) - 2; i >= 0 && l.parts[i].through == ""; i-- {
		p := &l.parts[i]
		start := end - p.rows
		for j := end - 1; j >= start; j-- {
			v := f.Items[j]
			if v.Running && v.ToolID == id {
				p.rows--
				p.bytes -= liveItemBytes(v)
				f.Items = slices.Delete(f.Items, j, j+1)
			}
		}
		end = start
	}
}

// Both a cumulative replay and a history handoff must honor the same tool
// coverage, including zero-ordinal overlays and aliases with different IDs.
func (l *routeLive) appendItem(f *driver.LiveFrame, p *livePart, v session.Item, offset int) {
	if v.ToolID != "" && l.tools[v.ToolID] {
		return
	}
	if v.MessageIndex > 0 {
		v.MessageIndex += offset
		if v.MessageIndex <= 0 {
			return
		}
	}
	if v.ToolID == "" && v.Role != "tool" {
		v.ID = l.claim(p.turn, v.ID)
	}
	f.Items = append(f.Items, v)
	p.rows++
	p.bytes += liveItemBytes(v)
}

// Drop whole sealed fragments first. For an oversized cumulative frame,
// evict whole messages, never half the blocks of a message. Neither operation
// moves the history cursor or changes the absolute message count.
func (l *routeLive) limit(f *driver.LiveFrame) {
	drop, used := 0, 0
	for i := range l.parts {
		used += l.parts[i].bytes
	}
	for len(l.parts) > 1 && (len(l.parts) > liveTailParts || len(f.Items)-drop > liveTailRows || used > liveTailBytes) {
		drop += l.parts[0].rows
		used -= l.parts[0].bytes
		l.parts[0] = livePart{}
		l.parts = l.parts[1:]
	}
	p := l.current()
	for drop < len(f.Items) && (len(f.Items)-drop > liveTailRows || used > liveTailBytes) {
		index := f.Items[drop].MessageIndex
		for drop < len(f.Items) && f.Items[drop].MessageIndex == index {
			used -= liveItemBytes(f.Items[drop])
			p.rows--
			drop++
		}
		p.bytes = used
	}
	if p.bytes > liveTailBytes {
		p.title, p.bytes = "", len(p.turn)
	}
	for _, v := range f.Items[:drop] {
		delete(l.ids, v.ID)
	}
	clear(f.Items[:drop])
	f.Items = f.Items[drop:]
	f.Title = ""
	for _, part := range l.parts {
		if part.title != "" {
			f.Title = part.title
			break
		}
	}
	if len(f.Items) == 0 && f.MessageCount == 0 {
		f = nil
	}
	l.frame = f
}
