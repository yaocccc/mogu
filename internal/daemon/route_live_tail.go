package daemon

import (
	"cmp"
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
)

const (
	liveTailParts = 64
	liveTailRows  = 512
	liveTailBytes = 8 << 20

	// Only the transcript owns rolled blocks. Until native readback they
	// share one extra payload budget, with a separate cap on small headers.
	liveScrollRows = 8192
)

// parts indexes one actor-owned buffer. A delta rewrites the last range,
// but can update a tool declared in an earlier request. base is the absolute
// message count before the frame, even after window eviction.
type livePart struct {
	base, rows, bytes int
	turn, title       string
	sameSend          bool              // another start of the same open send
	reports           map[string]string // native echo -> private operation; empty for public or ambiguous
	through           string            // verified terminal handoff, never set by a retry start
	prompt            [32]byte          // ephemeral request prompt match, not delivery evidence
	request           bool
	promptSeen        bool
	interrupted       bool
	scoped            bool
}

func (l *routeLive) current() *livePart { return &l.parts[len(l.parts)-1] }

// An echo must be unique across this send's attempts. A missing terminal
// cursor alone does not make an earlier run part of the same send.
func (l *routeLive) reportOperation(i int, key string) string {
	var op string
	for ; i >= 0; i-- {
		p := &l.parts[i]
		if id, ok := p.reports[key]; ok {
			if id == "" || op != "" {
				return ""
			}
			op = id
		}
		if !p.sameSend {
			return op
		}
	}
	return "" // an earlier attempt fell outside the retained tail
}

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
	l.displayTurn, l.shown = "", false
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
	n := len(v.Source) + len(v.ID) + len(v.Role) + len(v.OperationID) + len(v.Text) + len(v.Thinking) +
		len(v.ToolID) + len(v.ToolName) + len(v.ToolHint) + len(v.Arguments) + len(v.Details)
	if v.Display != nil {
		n += len(marshal(v.Display))
	}
	for _, image := range v.Images {
		n += len(image.Data) + len(image.MimeType)
	}
	return n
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

func (l *routeLive) setFrame(in *driver.LiveFrame, stable int, reports map[string]bool) {
	p := l.current()
	f := &driver.LiveFrame{MessageCount: max(0, p.base+in.MessageCount-stable)}
	if in.WindowStart > 0 {
		f.WindowStart = 1
	}
	if l.frame != nil {
		f.WindowStart = max(f.WindowStart, min(l.frame.WindowStart, p.base-stable+1))
		rows := l.frame.Items
		n := len(rows) - p.rows
		if in.WindowStart > 1 && p.base+in.WindowStart > stable+1 {
			// The displayed prefix now includes earlier parts. Keep their
			// handoff metadata, not a second copy in the mutable tail.
			f.WindowStart = p.base + in.WindowStart - stable
			for i := range l.parts[:len(l.parts)-1] {
				part := &l.parts[i]
				part.rows, part.bytes = 0, len(part.title)+len(part.turn)
			}
			n = 0
		}
		for _, v := range rows[n:] {
			delete(l.ids, v.ID)
		}
		clear(rows[n:])
		f.Items = rows[:n]
	}
	p.rows, p.turn, p.title = 0, l.displayTurn, in.Title
	p.prompt = in.PromptDigest
	p.bytes = len(p.title) + len(p.turn)
	for key, op := range in.UserEchoes {
		if !reports[op] {
			op = ""
		}
		maputil.Put(&p.reports, key, op)
	}
	for _, v := range in.Items {
		if p.scoped && p.turn != "" && v.ID != "" && v.ToolID == "" && v.Role != "tool" {
			v.ID = p.turn + ":" + v.ID
		}
		if v.ToolID != "" && (p.request || v.HasResult) && l.updateEarlierTool(f, v) {
			continue
		}
		l.appendItem(f, p, v, p.base-stable)
	}
	// A request's prompt and answer share a cumulative frame. If the
	// answer grows past the remaining budget, shed the live attachment
	// rather than the entire prompt. Native history retains the image.
	if p.bytes > liveTailBytes && p.prompt != [32]byte{} && p.rows > 0 {
		user := &f.Items[len(f.Items)-p.rows]
		if user.Role == "user" && len(user.Images) > 0 {
			p.bytes -= liveItemBytes(*user)
			user.Images = nil
			if user.Text == "" {
				user.Text = "[image omitted]"
			}
			p.bytes += liveItemBytes(*user)
		}
	}
	l.limit(f)
}

// Overlapping requests can split a call and its updates across prompts.
// Keep the original card even if the first request already stopped running.
// Ordinary retries instead replace running overlays at the result position.
func (l *routeLive) updateEarlierTool(f *driver.LiveFrame, next session.Item) bool {
	current := l.current()
	end := len(f.Items) - current.rows
	for i := len(l.parts) - 2; i >= 0 && l.parts[i].through == ""; i-- {
		p := &l.parts[i]
		start := end - p.rows
		for j := end - 1; j >= start; j-- {
			v := f.Items[j]
			if v.ToolID != next.ToolID {
				continue
			}
			if current.request && p.request {
				next.ID = v.ID
				next.ToolName = cmp.Or(next.ToolName, v.ToolName)
				next.Text = cmp.Or(next.Text, v.Text)
				if session.ApplyToolUpdate(&f.Items[j], next) {
					p.bytes += liveItemBytes(f.Items[j]) - liveItemBytes(v)
				}
				return true
			}
			if v.Running && next.HasResult {
				p.rows--
				p.bytes -= liveItemBytes(v)
				f.Items = slices.Delete(f.Items, j, j+1)
			}
		}
		end = start
	}
	return false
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
		end := drop + l.parts[0].rows
		if f.WindowStart > 0 || len(f.Items)-drop > liveTailRows {
			// A new fragment may fill the window before an older one
			// hands off to history. Don't leave a hole at the join.
			for _, v := range f.Items[drop:end] {
				f.WindowStart = max(f.WindowStart, v.MessageIndex+1)
			}
		}
		drop = end
		used -= l.parts[0].bytes
		l.parts[0] = livePart{}
		l.parts = l.parts[1:]
	}
	p := l.current()
	first := drop
	for drop < len(f.Items) && (len(f.Items)-drop > liveTailRows || used > liveTailBytes) {
		used -= liveItemBytes(f.Items[drop])
		drop++
	}
	if drop > first {
		n, through := driver.LiveWindowCut(f.Items[first:], drop-first)
		for _, v := range f.Items[drop : first+n] {
			used -= liveItemBytes(v)
		}
		f.WindowStart = max(f.WindowStart, through+1)
		p.rows -= n
		p.bytes = used
		drop = first + n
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
