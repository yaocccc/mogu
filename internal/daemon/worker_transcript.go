package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync/atomic"
	"time"
	"weak"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/extensions/worker"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// session.workerTranscript serves the read-only conversation of one Worker
// task (pi-goui hostui/worker_session.go). Recordings are read only through
// the running Pi's extension bridge (worker.transcript), never from disk and
// never by starting Pi. One replay per (handle, descriptor) is shared by all
// clients; the actor owns it and reads run on h.ops, one at a time.

var workerTranscriptTimeout = 15 * time.Second

const (
	workerTranscriptEntries = 16                     // cached recordings per session
	workerTranscriptIdle    = 5 * time.Minute        // unused entries are dropped
	workerTranscriptFresh   = 250 * time.Millisecond // polls within this window share a read
	workerTranscriptRetry   = 2 * time.Second        // back off after a failed bridge read
	workerTranscriptGrace   = 3 * time.Second        // a finished task's terminal record may lag
	workerTranscriptBytes   = 8 << 20                // approximate bound of one reply's items
)

// transcriptRevisions makes revisions unique within the daemon run, so a
// recreated entry never matches a revision a client already holds.
var transcriptRevisions atomic.Uint64

type transcriptEntry struct {
	parent  workerParent
	d       worker.Transcript
	model   string
	replay  worker.Replay
	cursor  worker.Cursor
	client  *rpc.Client // the Pi whose reader owns cursor
	out     proto.WorkerTranscript
	shown   bool         // out holds a successful read
	failure *proto.Error // the first read failed before any content
	reading bool
	more    bool // the last read stopped at its chunk limit
	waiters []func()
	readAt  time.Time
	used    time.Time
	settled time.Time // when the task stopped being active
}

func transcriptProblem(reason, msg string) *proto.Error {
	return &proto.Error{Code: proto.CodeUnavailable, Message: msg, Reason: reason}
}

// Native tool reports, unlike cold snapshot entries, belong to the Pi that
// actually emitted them. Keep identifiers only and discard them on release.
func (h *handle) observeWorkerReports(tool string, details json.RawMessage) {
	if tool == "" || h.client == nil {
		return
	}
	var reported map[int]string
	for _, t := range worker.Tasks("worker", details) {
		if t.Transcript != nil && !t.Malformed {
			maputil.Put(&reported, t.Index, t.Transcript.ID)
		}
	}
	if len(reported) == 0 {
		delete(h.workerReports, tool)
		return
	}
	maputil.Put(&h.workerReports, tool, reported)
}

func (h *handle) workerAccess(p *peer, v proto.WorkerTranscriptParams) error {
	if err := h.s.handleAccess(p, h, proto.MethodSessionWorkerTranscript); err != nil {
		return err
	}
	_, subscribed := h.subs[p]
	switch {
	case h.routes.transition.Load() || h.segmented() || h.usesController() || (v.BindingEpoch != nil && *v.BindingEpoch != h.routes.epoch):
		return logicalUnavailable("binding_changed")
	case !p.routes.Load():
		return nil // compatible pure Pi only, checked above
	case !subscribed || (v.BindingEpoch == nil && h.routes.epoch > 1):
		return logicalUnavailable("binding_changed")
	case h.client == nil || h.phase != proto.PhaseLive:
		return transcriptProblem(proto.WorkerTranscriptNotLive, "the session has no running Pi")
	case h.logicalID == "" || h.creation != nil || h.selected == nil:
		return logicalUnavailable("identity_pending")
	}
	m, err := h.routeMember(p)
	if err != nil {
		return err
	}
	if !h.matchesPiFile(m.Key) || h.s.legacyPath(m) != h.file {
		return logicalUnavailable("binding_changed")
	}
	return nil
}

// Session payloads are immutable. Index the parsed tasks by byte identity
// without keeping superseded (potentially very large) reports alive.
type workerParent struct {
	data  weak.Pointer[byte]
	size  int
	tasks []worker.Task
}

func (h *handle) workerParent(details json.RawMessage) workerParent {
	if len(details) == 0 {
		return workerParent{}
	}
	// The per-session recording cache is bounded by workerTranscriptEntries.
	for _, e := range h.transcripts {
		if e.parent.size == len(details) && e.parent.data.Value() == &details[0] {
			return e.parent
		}
	}
	return workerParent{weak.Make(&details[0]), len(details), worker.Tasks("worker", details)}
}

type workerMatch struct {
	worker.Task
	parent workerParent
}

// workerTask finds the addressed task among the Worker items of the current
// transcript. Only declared recordings are accepted.
func (h *handle) workerTask(v proto.WorkerTranscriptParams, liveOnly bool) (workerMatch, *proto.Error) {
	byID := v.ID != ""
	if byID == (v.ToolID != "" || v.Task != nil) || !byID && (v.ToolID == "" || v.Task == nil) {
		return workerMatch{}, &proto.Error{Code: proto.CodeBadRequest, Message: "give either id or toolId and task"}
	}
	if byID && !worker.ValidID(v.ID) {
		return workerMatch{}, &proto.Error{Code: proto.CodeBadRequest, Message: "invalid Worker transcript id"}
	}
	needle := []byte(v.ID)
	items := h.state.Items
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		if it.ToolName != "worker" || (byID && !bytes.Contains(it.Details, needle)) || (!byID && it.ToolID != v.ToolID) {
			continue
		}
		parent := h.workerParent(it.Details)
		for _, t := range parent.tasks {
			if liveOnly && t.Transcript != nil && (it.SegmentID != "" || h.workerReports[it.ToolID][t.Index] != t.Transcript.ID) {
				continue
			}
			switch {
			case byID && t.Transcript != nil && t.Transcript.ID == v.ID:
				return workerMatch{t, parent}, nil
			case !byID && t.Index == *v.Task:
				if t.Malformed {
					return workerMatch{}, transcriptProblem(proto.WorkerTranscriptInvalid, "the task's recording descriptor is invalid")
				}
				if t.Transcript == nil {
					return workerMatch{}, transcriptProblem(proto.WorkerTranscriptNotRecorded, "the task saved no recording")
				}
				return workerMatch{t, parent}, nil
			}
		}
	}
	return workerMatch{}, &proto.Error{Code: proto.CodeNotFound, Message: "unknown Worker transcript"}
}

func (h *handle) workerTranscript(p *peer, id uint64, raw json.RawMessage) {
	var v proto.WorkerTranscriptParams
	if err := decode(raw, &v); err != nil {
		p.reply(id, nil, err)
		return
	}
	if err := h.workerAccess(p, v); err != nil {
		p.reply(id, nil, err)
		return
	}
	liveOnly := p.routes.Load() || h.routes.epoch > 1
	task, perr := h.workerTask(v, liveOnly)
	if perr != nil {
		p.reply(id, nil, perr)
		return
	}
	now := time.Now()
	h.pruneTranscripts(now)
	e := h.transcripts[task.Transcript.ID]
	if e == nil {
		if h.phase != proto.PhaseLive || h.client == nil {
			p.reply(id, nil, transcriptProblem(proto.WorkerTranscriptNotLive, "the session has no running Pi"))
			return
		}
		if !h.evictTranscript() {
			p.reply(id, nil, problem(proto.CodeBusy, "too many Worker transcripts are being read"))
			return
		}
		e = &transcriptEntry{}
		maputil.Put(&h.transcripts, task.Transcript.ID, e)
	}
	e.parent = task.parent
	e.d, e.model, e.used = *task.Transcript, task.ModelID, now
	if worker.Active(task.Status) {
		e.settled = time.Time{}
	} else if e.settled.IsZero() {
		e.settled = now
	}
	if !e.reading && (h.phase != proto.PhaseLive || h.client == nil || !e.stale(now)) {
		e.reply(p, id, v.Revision)
		return
	}
	c, epoch := h.client, h.routes.epoch
	reply := func() {
		if c != h.client || epoch != h.routes.epoch || h.transcripts[task.Transcript.ID] != e {
			p.reply(id, nil, logicalUnavailable("binding_changed"))
			return
		}
		if err := h.workerAccess(p, v); err != nil {
			p.reply(id, nil, err)
			return
		}
		current, perr := h.workerTask(v, liveOnly)
		if perr != nil || current.Transcript.ID != task.Transcript.ID {
			p.reply(id, nil, logicalUnavailable("binding_changed"))
			return
		}
		e.parent = current.parent
		e.reply(p, id, v.Revision)
	}
	e.waiters = append(e.waiters, reply)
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
		return now.Sub(e.readAt) >= workerTranscriptRetry
	case e.replay.Stopped:
		return false
	}
	return now.Sub(e.readAt) >= workerTranscriptFresh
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
		if !e.reading && now.Sub(e.used) > workerTranscriptIdle {
			delete(h.transcripts, id)
		}
	}
}

// evictTranscript makes room for one entry, dropping the least recently used
// idle one; false when every entry is being read.
func (h *handle) evictTranscript() bool {
	if len(h.transcripts) < workerTranscriptEntries {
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

func (h *handle) readTranscript(e *transcriptEntry, now time.Time) {
	c := h.client
	if e.client != c {
		// A new Pi has its own reader: start from the header again.
		e.client, e.cursor = c, worker.Cursor{}
	}
	cursor, d := e.cursor, e.d
	file, nativeID := h.file, h.state.ID
	// Only one read can own this recording. Apply detaches new records;
	// an empty poll can keep the entire last published view.
	prepared := e.replay
	taskEnded := !e.settled.IsZero() && now.Sub(e.settled) > workerTranscriptGrace
	model, shown := e.model, e.shown
	e.reading = true
	h.goWithTimeout(h.s.ctx, workerTranscriptTimeout, func(ctx context.Context) {
		identityErr := pirpc.VerifyIdentity(ctx, c, file, nativeID)
		var next worker.Cursor
		var batch worker.Batch
		var err error
		if identityErr == nil {
			next, batch, err = cursor.Read(ctx, c, d)
			if err == nil {
				identityErr = pirpc.VerifyIdentity(ctx, c, file, nativeID)
			}
		}
		if errors.Is(identityErr, context.DeadlineExceeded) {
			// Discard any unverified result and keep the last verified cursor.
			next, batch, err = cursor, worker.Batch{}, identityErr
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
				for _, reply := range e.waiters {
					reply()
				}
				e.waiters = nil
			})
			return
		}
		if err == nil || shown {
			prepared.Apply(worker.ReplayRead{Batch: batch, Descriptor: d, Err: err, Partial: next.Partial(), TaskEnded: taskEnded})
		}
		out := proto.WorkerTranscript{Model: model}
		if out.Model == "" {
			out.Model = prepared.Model()
		}
		if len(batch.Records) > 0 && prepared.Err == nil && err == nil {
			items, tail := prepared.ItemParts()
			out.Items, out.Omitted = boundItems(items, tail, workerTranscriptBytes)
		}
		h.post(func() { h.transcriptRead(e, c, next, batch, err, prepared, out) })
	})
}

func (h *handle) transcriptRead(e *transcriptEntry, c *rpc.Client, next worker.Cursor, batch worker.Batch, err error, replay worker.Replay, out proto.WorkerTranscript) {
	e.reading, e.readAt = false, time.Now()
	waiters := e.waiters
	e.waiters = nil
	defer func() {
		for _, w := range waiters {
			w()
		}
	}()
	if c != h.client {
		e.client = nil // that Pi stopped; a later one reads from the header
		return
	}
	if err != nil && !e.shown {
		reason := worker.Reason(err)
		e.failure = transcriptProblem(reason, err.Error())
		e.cursor, e.more = worker.Cursor{}, false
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
		out.Reason = worker.Reason(replay.Err)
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
func boundItems(items []view.Item, tail *session.PreparedTail, limit int) ([]view.Item, int) {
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
		size += itemSize(&items[start-1])
		if size > limit {
			break
		}
		start--
	}
	kept := items[start:]
	if tail != nil {
		kept = slices.Clone(kept)
		kept[len(kept)-1] = last
	}
	return kept, start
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
