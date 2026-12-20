package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// session.workerTranscript serves read-only child conversations. Recordings
// are read only through the running Pi's extension bridge, never from disk
// and never by starting Pi. The actor owns the shared replays; reads run on
// h.ops, one at a time.

var subsessionTranscriptTimeout = 15 * time.Second

const (
	subsessionTranscriptEntries = 16                     // cached recordings per session
	subsessionTranscriptIdle    = 5 * time.Minute        // unused entries are dropped
	subsessionTranscriptFresh   = 250 * time.Millisecond // polls within this window share a read
	subsessionTranscriptRetry   = 2 * time.Second        // back off after a failed bridge read
	subsessionTranscriptGrace   = 3 * time.Second        // a finished task's terminal record may lag
	subsessionTranscriptBytes   = 8 << 20                // approximate bound of one reply's items
)

// transcriptRevisions makes revisions unique within the daemon run, so a
// recreated entry never matches a revision a client already holds.
var transcriptRevisions atomic.Uint64

// The cache is indexed by UUID for compatibility, but neither a cursor nor
// a published result can cross a reader, occurrence or writer generation.
type transcriptBinding struct {
	childReader
	epoch  uint64
	toolID string
	index  int
	d      subsession.Transcript
	grant  *childGrant // exact occurrence, including across same-ID reuse
}

type transcriptWaiter struct {
	peer  *peer
	query proto.WorkerTranscriptParams
	reply func()
}

type transcriptEntry struct {
	transcriptBinding
	parent  subsessionParent
	model   string
	replay  subsession.Replay
	cursor  subsession.Cursor
	client  *rpc.Client
	writer  *execution.Session
	out     proto.WorkerTranscript
	shown   bool         // out holds a successful read
	failure *proto.Error // the first read failed before any content
	reading bool
	more    bool // the last read stopped at its chunk limit
	waiters []transcriptWaiter
	readAt  time.Time
	used    time.Time
	settled time.Time // when the task stopped being active
}

func transcriptProblem(reason, msg string) *proto.Error {
	return &proto.Error{Code: proto.CodeUnavailable, Message: msg, Reason: reason}
}

func (h *handle) subsessionAccess(p *peer, v proto.WorkerTranscriptParams) error {
	if err := h.s.handleAccess(p, h, proto.MethodSessionWorkerTranscript); err != nil {
		return err
	}
	_, subscribed := h.subs[p]
	switch {
	case !h.ownerCapabilities().WorkerTranscript:
		return logicalUnavailable("read_only")
	case h.routes.transition.Load() || h.routes.bindingClosing() || h.routes.releasing != nil || h.retired ||
		(v.BindingEpoch != nil && *v.BindingEpoch != h.routes.epoch):
		return logicalUnavailable("binding_changed")
	case !subscribed || (v.BindingEpoch == nil && h.routes.epoch > 1):
		return logicalUnavailable("binding_changed")
	case h.client == nil && h.routes.writer == nil || h.phase != proto.PhaseLive:
		return transcriptProblem(proto.WorkerTranscriptNotLive, "the session has no live writer")
	case h.logicalID == "" || !h.usesController() && h.selected == nil:
		return logicalUnavailable("identity_pending")
	}
	m, err := h.routeMember(p)
	if h.usesController() {
		w := h.routes.writer
		if err != nil || w == nil || w.Source().Key != m.Key || w.Source().Epoch != h.routes.epoch ||
			h.routes.writerInstance != m.Instance || h.hidden || h.s.blockedRouteWriter(m.Instance, m.Key) {
			return logicalUnavailable("binding_changed")
		}
		return nil
	}
	if h.creation != nil {
		// A reservation has no catalog key yet. routeMember verifies the
		// creator and startup inode; never expose native path errors.
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return logicalUnavailable("identity_pending")
		}
		if err != nil {
			return logicalUnavailable("binding_changed")
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !h.matchesPiFile(m.Key) || h.s.primaryPiPath(m) != h.file {
		return logicalUnavailable("binding_changed")
	}
	return nil
}

type subsessionMatch struct {
	subsession.Task
	parent subsessionParent
	toolID string
	grant  *childGrant
}

func (m subsessionMatch) binding(epoch uint64) transcriptBinding {
	return transcriptBinding{m.parent.childReader, epoch, m.toolID, m.Index, *m.Transcript, m.grant}
}

// subsessionTask requires both a current declaration and an exact live grant.
func (h *handle) subsessionTask(v proto.WorkerTranscriptParams) (subsessionMatch, *proto.Error) {
	byID := v.ID != ""
	if byID == (v.ToolID != "" || v.Task != nil) || !byID && (v.ToolID == "" || v.Task == nil) {
		return subsessionMatch{}, &proto.Error{Code: proto.CodeBadRequest, Message: "give either id or toolId and task"}
	}
	if byID && !subsession.ValidID(v.ID) {
		return subsessionMatch{}, &proto.Error{Code: proto.CodeBadRequest, Message: "invalid subsession transcript id"}
	}
	views := h.childViews()
	needle := []byte(v.ID)
	items := h.state.Items
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		if it.ToolID == "" || (!byID && it.ToolID != v.ToolID) {
			continue
		}
		// A UUID may contain JSON Unicode escapes. Let the descriptor
		// decoder match those before checking the live grant below.
		if byID && (!views.HasChildren(h.itemDriver(), it.ToolName) ||
			!bytes.Contains(it.Details, needle) && !bytes.Contains(it.Details, []byte(`\u`))) {
			continue
		}
		parent := h.subsessionParent(views, it.ToolName, it.Details)
		for _, t := range parent.tasks {
			if byID {
				if t.Transcript == nil || t.Transcript.ID != v.ID {
					continue
				}
			} else if t.Index != *v.Task {
				continue
			}
			if t.Malformed {
				return subsessionMatch{}, transcriptProblem(proto.WorkerTranscriptInvalid, "the task's recording descriptor is invalid")
			}
			if t.Transcript == nil {
				return subsessionMatch{}, transcriptProblem(proto.WorkerTranscriptNotRecorded, "the task saved no recording")
			}
			if h.client == nil && h.routes.writer == nil {
				return subsessionMatch{}, transcriptProblem(proto.WorkerTranscriptNotLive, "the session has no live writer")
			}
			grant := h.childReports.grants[it.ToolID][t.Index]
			if h.childReports.current(h) && grant != nil && *grant == parent.grant(*t.Transcript) {
				return subsessionMatch{t, parent, it.ToolID, grant}, nil
			}
		}
	}
	return subsessionMatch{}, &proto.Error{Code: proto.CodeNotFound, Message: "unknown subsession transcript"}
}

func (h *handle) subsessionTranscript(p *peer, id uint64, raw json.RawMessage) {
	var v proto.WorkerTranscriptParams
	if err := decode(raw, &v); err != nil {
		p.reply(id, nil, err)
		return
	}
	if err := h.subsessionAccess(p, v); err != nil {
		p.reply(id, nil, err)
		return
	}
	task, perr := h.subsessionTask(v)
	if perr != nil {
		p.reply(id, nil, perr)
		return
	}
	now := time.Now()
	h.pruneTranscripts(now)
	binding := task.binding(h.routes.epoch)
	e := h.transcripts[task.Transcript.ID]
	if e != nil && e.transcriptBinding != binding {
		if e.reading {
			p.reply(id, nil, problem(proto.CodeBusy, "a previous recording is still being read"))
			return
		}
		delete(h.transcripts, task.Transcript.ID)
		e = nil
	}
	if e == nil {
		if !h.evictTranscript() {
			p.reply(id, nil, problem(proto.CodeBusy, "too many subsession transcripts are being read"))
			return
		}
		e = &transcriptEntry{transcriptBinding: binding}
		maputil.Put(&h.transcripts, task.Transcript.ID, e)
	}
	e.parent = task.parent
	e.model, e.used = task.ModelID, now
	if task.Active {
		e.settled = time.Time{}
	} else if e.settled.IsZero() {
		e.settled = now
	}
	if !e.reading && !e.stale(now) {
		e.reply(p, id, v.Revision)
		return
	}
	c, writer, epoch := h.client, h.routes.writer, h.routes.epoch
	reply := func() {
		if c != h.client || writer != h.routes.writer || epoch != h.routes.epoch {
			p.reply(id, nil, logicalUnavailable("binding_changed"))
			return
		}
		if err := h.subsessionAccess(p, v); err != nil {
			p.reply(id, nil, err)
			return
		}
		current, perr := h.subsessionTask(v)
		if h.transcripts[task.Transcript.ID] != e || perr != nil || current.binding(epoch) != binding {
			p.reply(id, nil, logicalUnavailable("binding_changed"))
			return
		}
		e.parent = current.parent
		e.reply(p, id, v.Revision)
	}
	e.waiters = append(e.waiters, transcriptWaiter{p, v, reply})
	if !e.reading {
		h.readTranscript(e, now)
	}
}

// stale reports whether a poll needs a new read.
func (e *transcriptEntry) stale(now time.Time) bool {
	switch {
	case e.more:
		return true
	case e.failure != nil || e.replay.Err != nil && !e.replay.Stopped:
		return now.Sub(e.readAt) >= subsessionTranscriptRetry
	case e.replay.Stopped:
		return false
	}
	return now.Sub(e.readAt) >= subsessionTranscriptFresh
}

func (e *transcriptEntry) reply(p *peer, id uint64, revision uint64) {
	switch {
	case !e.shown && e.failure != nil:
		p.reply(id, nil, e.failure)
	case !e.shown:
		p.reply(id, nil, transcriptProblem(proto.WorkerTranscriptNotLive, "the session has no running Pi"))
	case revision != 0 && revision == e.out.Revision:
		p.reply(id, proto.WorkerTranscript{ID: e.out.ID, Revision: e.out.Revision, Unchanged: true, Busy: e.out.Busy, Ended: e.out.Ended}, nil)
	default:
		p.reply(id, e.out, nil)
	}
}

// pruneTranscripts drops entries no client asked for recently.
func (h *handle) pruneTranscripts(now time.Time) {
	for id, e := range h.transcripts {
		if !e.reading && now.Sub(e.used) > subsessionTranscriptIdle {
			delete(h.transcripts, id)
		}
	}
}

// evictTranscript makes room for one entry, dropping the least recently used
// idle one; false when every entry is being read.
func (h *handle) evictTranscript() bool {
	if len(h.transcripts) < subsessionTranscriptEntries {
		return true
	}
	victim := ""
	for id, e := range h.transcripts {
		if !e.reading && (victim == "" || e.used.Before(h.transcripts[victim].used)) {
			victim = id
		}
	}
	if victim == "" {
		return false
	}
	delete(h.transcripts, victim)
	return true
}

// Shared reads require at least one still-authorized subscriber. Other
// waiters always revalidate individually before receiving the result.
func (h *handle) recordingAllowed(e *transcriptEntry) bool {
	if h.transcripts[e.d.ID] != e || e.writer != h.routes.writer || e.client != h.client || e.epoch != h.routes.epoch {
		return false
	}
	for _, w := range e.waiters {
		if w.peer.ctx.Err() == nil && h.subsessionAccess(w.peer, w.query) == nil {
			if m, err := h.subsessionTask(w.query); err == nil && m.binding(e.epoch) == e.transcriptBinding {
				return true
			}
		}
	}
	return false
}

func (h *handle) readTranscript(e *transcriptEntry, now time.Time) {
	c, writer := h.client, h.routes.writer
	if e.client != c || e.writer != writer {
		e.client, e.writer, e.cursor = c, writer, subsession.Cursor{}
	}
	var source driver.RecordingReader = writer
	if c != nil {
		source = pi.RecordingReader(c)
	}
	cursor, d, reader := e.cursor, e.d, e.childReader
	file, nativeID := h.file, h.state.ID
	// Only one read can own this recording. Apply detaches new records;
	// an empty poll can keep the entire last published view.
	prepared := e.replay
	taskEnded := !e.settled.IsZero() && now.Sub(e.settled) > subsessionTranscriptGrace
	model, shown := e.model, e.shown
	e.reading = true
	h.goWithTimeout(h.s.ctx, subsessionTranscriptTimeout, func(ctx context.Context) {
		check := func(ctx context.Context) error {
			if c != nil {
				if err := pirpc.VerifyIdentity(ctx, c, file, nativeID); err != nil {
					return err
				}
			}
			allowed, ok := askActor(ctx, h, func() bool { return h.recordingAllowed(e) })
			if !ok || !allowed {
				return logicalUnavailable("binding_changed")
			}
			return nil
		}
		identityErr := check(ctx)
		var next subsession.Cursor
		var batch subsession.Batch
		var err error
		if identityErr == nil {
			next, batch, err = cursor.ReadGranted(ctx, source, reader.method, d, func(ctx context.Context) error {
				identityErr = check(ctx)
				return identityErr
			})
			if identityErr == nil && err == nil {
				identityErr = check(ctx)
			}
			if errors.Is(err, driver.ErrHistory) || errors.Is(err, driver.ErrClosed) {
				identityErr = err
			}
		}
		if errors.Is(identityErr, context.DeadlineExceeded) {
			// Discard any unverified result and keep the last verified cursor.
			next, batch, err = cursor, subsession.Batch{}, identityErr
		} else if identityErr != nil {
			h.post(func() {
				if c == h.client {
					var drift *pirpc.IdentityError
					if errors.As(identityErr, &drift) {
						h.failed(identityErr)
					}
				}
				if h.transcripts[d.ID] == e {
					delete(h.transcripts, d.ID)
				}
				for _, w := range e.waiters {
					w.reply()
				}
				e.waiters = nil
			})
			return
		}
		if err == nil || shown {
			prepared.Apply(subsession.ReplayRead{Batch: batch, Descriptor: d, Err: err, Partial: next.Partial(), TaskEnded: taskEnded})
		}
		out := proto.WorkerTranscript{Model: model}
		if out.Model == "" {
			out.Model = prepared.Model()
		}
		if len(batch.Records) > 0 && prepared.Err == nil && err == nil {
			items, tail := prepared.ItemParts()
			out.Items, out.Omitted = reader.boundItems(items, tail, subsessionTranscriptBytes)
		}
		h.post(func() {
			if h.transcripts[d.ID] == e && !h.recordingAllowed(e) {
				delete(h.transcripts, d.ID)
			}
			h.transcriptRead(e, c, next, batch, err, prepared, out)
		})
	})
}

func (h *handle) transcriptRead(e *transcriptEntry, c *rpc.Client, next subsession.Cursor, batch subsession.Batch, err error, replay subsession.Replay, out proto.WorkerTranscript) {
	e.reading, e.readAt = false, time.Now()
	waiters := e.waiters
	e.waiters = nil
	defer func() {
		for _, w := range waiters {
			w.reply()
		}
	}()
	if c != h.client || e.writer != h.routes.writer {
		e.client, e.writer = nil, nil
		return
	}
	if err != nil && !e.shown {
		reason := subsession.Reason(err)
		e.failure = transcriptProblem(reason, err.Error())
		e.cursor, e.more = subsession.Cursor{}, false
		return
	}
	e.failure = nil
	if err == nil && replay.Err == nil {
		e.cursor, e.more = next, batch.More
	} else {
		e.more = false // Never advance past a failed batch.
	}
	e.replay = replay
	out.ID, out.Busy, out.Ended = e.d.ID, replay.Busy(), replay.Stopped
	out.Status, out.Incomplete, out.Error = replay.Status, replay.Incomplete, replay.Detail
	if replay.Err != nil {
		out.Reason = subsession.Reason(replay.Err)
	}
	if len(batch.Records) == 0 || replay.Err != nil {
		out.Items, out.Omitted = e.out.Items, e.out.Omitted
	}
	if !e.shown || !sameTranscript(e.out, out, replay.TailOnly()) {
		out.Revision = transcriptRevisions.Add(1)
		e.out = out
	}
	e.shown = true
}

func sameTranscript(prev, next proto.WorkerTranscript, tailOnly bool) bool {
	prev.Revision = 0
	// Bounding may drop more items or clip away the entire change. Compare
	// the actual published tail, and always include omission and status fields.
	if n := len(next.Items); tailOnly && n > 0 && n == len(prev.Items) {
		prev.Items, next.Items = prev.Items[n-1:], next.Items[n-1:]
	}
	return reflect.DeepEqual(prev, next)
}

// boundItems keeps the newest items whose approximate encoded size fits in
// limit; at least the last item is kept, with its text clipped if needed.
func (reader childReader) boundItems(items []view.Item, tail *session.PreparedTail, limit int) ([]view.Item, int) {
	if len(items) == 0 {
		return nil, 0
	}
	start := len(items) - 1
	last := items[start]
	if tail != nil {
		last = tail.Item()
	}
	size := itemSize(&last)
	if size > limit {
		last.Text = clipTail(last.Text, limit/2)
		last.Thinking = clipTail(last.Thinking, limit/8)
		if len(last.Arguments)+len(last.Details) > limit/4 {
			last.Arguments, last.Details = nil, nil
		}
		last.Images = nil
		return []view.Item{last}, start
	}
	for start > 0 {
		n := itemSize(&items[start-1])
		if size+n > limit {
			break
		}
		size += n
		start--
	}
	kept := items[start:]
	if tail != nil {
		kept = slices.Clone(kept)
		kept[len(kept)-1] = last
	}
	return reader.registry.Value().ProjectMessages(reader.name, kept, limit-size), start
}

func itemSize(v *view.Item) int {
	n := 256 + len(v.Text) + len(v.Thinking) + len(v.Arguments) + len(v.Details)
	for _, i := range v.Images {
		n += len(i.Data) + len(i.MimeType)
	}
	return n
}

// clipTail keeps the last max bytes of s on a UTF-8 boundary.
func clipTail(s string, max int) string {
	if len(s) <= max {
		return s
	}
	i := len(s) - max
	for i < len(s) && s[i]&0xC0 == 0x80 {
		i++
	}
	return "…" + s[i:]
}
