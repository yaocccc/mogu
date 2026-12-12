package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/extensions/worker"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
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
	workerTranscriptRetry   = 2 * time.Second        // a failed first read is retried after this
	workerTranscriptGrace   = 3 * time.Second        // a finished task's terminal record may lag
	workerTranscriptBytes   = 8 << 20                // approximate bound of one reply's items
)

// transcriptRevisions makes revisions unique within the daemon run, so a
// recreated entry never matches a revision a client already holds.
var transcriptRevisions atomic.Uint64

type transcriptEntry struct {
	d       worker.Transcript
	model   string
	status  string // the task's status in the parent transcript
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
			if reported == nil {
				reported = make(map[int]string)
			}
			reported[t.Index] = t.Transcript.ID
		}
	}
	if len(reported) == 0 {
		delete(h.workerReports, tool)
		return
	}
	if h.workerReports == nil {
		h.workerReports = make(map[string]map[int]string)
	}
	h.workerReports[tool] = reported
}

func (h *handle) workerAccess(p *peer, v proto.WorkerTranscriptParams) error {
	if err := h.s.handleAccess(p, h, proto.MethodSessionWorkerTranscript); err != nil {
		return err
	}
	if h.routes.transition.Load() || h.segmented() || h.usesController() || (v.BindingEpoch != nil && *v.BindingEpoch != h.routes.epoch) {
		return logicalUnavailable("binding_changed")
	}
	if !p.routes.Load() {
		return nil // compatible pure Pi only, checked above
	}
	if _, subscribed := h.subs[p]; !subscribed || (v.BindingEpoch == nil && h.routes.epoch > 1) {
		return logicalUnavailable("binding_changed")
	}
	if h.client == nil || h.phase != proto.PhaseLive {
		return transcriptProblem(proto.WorkerTranscriptNotLive, "the session has no running Pi")
	}
	if h.logicalID == "" || h.creation != nil || h.selected == nil {
		return logicalUnavailable("identity_pending")
	}
	m, err := h.routeMember(p)
	if err != nil {
		return err
	}
	inode, _, _ := strings.Cut(m.Key.Discriminator, ":")
	if m.Key.ID != h.state.ID || inode != legacyInode(h.selected) || h.s.legacyPath(m) != h.file {
		return logicalUnavailable("binding_changed")
	}
	return nil
}

// workerTask finds the addressed task among the Worker items of the current
// transcript. Only declared recordings are accepted.
func (h *handle) workerTask(v proto.WorkerTranscriptParams, liveOnly bool) (worker.Task, *proto.Error) {
	byID := v.ID != ""
	if byID == (v.ToolID != "" || v.Task != nil) || !byID && (v.ToolID == "" || v.Task == nil) {
		return worker.Task{}, &proto.Error{Code: proto.CodeBadRequest, Message: "give either id or toolId and task"}
	}
	if byID && !worker.ValidID(v.ID) {
		return worker.Task{}, &proto.Error{Code: proto.CodeBadRequest, Message: "invalid Worker transcript id"}
	}
	needle := []byte(v.ID)
	items := h.state.Items
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		if it.ToolName != "worker" || (byID && !bytes.Contains(it.Details, needle)) || (!byID && it.ToolID != v.ToolID) {
			continue
		}
		for _, t := range worker.Tasks(it.ToolName, it.Details) {
			if liveOnly && t.Transcript != nil && (it.SegmentID != "" || h.workerReports[it.ToolID][t.Index] != t.Transcript.ID) {
				continue
			}
			switch {
			case byID && t.Transcript != nil && t.Transcript.ID == v.ID:
				return t, nil
			case !byID && t.Index == *v.Task:
				if t.Malformed {
					return t, transcriptProblem(proto.WorkerTranscriptInvalid, "the task's recording descriptor is invalid")
				}
				if t.Transcript == nil {
					return t, transcriptProblem(proto.WorkerTranscriptNotRecorded, "the task saved no recording")
				}
				return t, nil
			}
		}
	}
	return worker.Task{}, &proto.Error{Code: proto.CodeNotFound, Message: "unknown Worker transcript"}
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
		if h.transcripts == nil {
			h.transcripts = map[string]*transcriptEntry{}
		}
		e = &transcriptEntry{}
		h.transcripts[task.Transcript.ID] = e
	}
	e.d, e.model, e.status, e.used = *task.Transcript, task.ModelID, task.Status, now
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
	case e.failure != nil:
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
	prepared := e.replay.Detached()
	taskEnded := !e.settled.IsZero() && now.Sub(e.settled) > workerTranscriptGrace
	model, shown := e.model, e.shown
	e.reading = true
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, workerTranscriptTimeout)
		defer cancel()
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
		if identityErr != nil {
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
		var items []view.Item
		if err == nil || shown {
			prepared.Apply(worker.ReplayRead{Batch: batch, Descriptor: d, Err: err, Partial: next.Partial(), TaskEnded: taskEnded})
			for _, a := range prepared.View().Items {
				items = append(items, ownedItem(item(a)))
			}
		}
		if model == "" {
			model = prepared.Model()
		}
		h.post(func() { h.transcriptRead(e, c, next, batch, err, prepared, items, model) })
	})
}

func ownedItem(v view.Item) view.Item {
	v.Arguments = slices.Clone(v.Arguments)
	v.Details = slices.Clone(v.Details)
	v.Images = slices.Clone(v.Images)
	return v
}

func (h *handle) transcriptRead(e *transcriptEntry, c *rpc.Client, next worker.Cursor, batch worker.Batch, err error, replay worker.Replay, items []view.Item, model string) {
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
	if err == nil {
		e.cursor, e.more = next, batch.More
	} else {
		e.more = false // the replay stopped on the failure
	}
	e.replay = replay
	out := proto.WorkerTranscript{
		ID: e.d.ID, Model: model, Busy: replay.Busy(), Ended: replay.Stopped,
		Status: replay.Status, Incomplete: replay.Incomplete, Error: replay.Detail,
	}
	if replay.Err != nil {
		out.Reason = worker.Reason(replay.Err)
	}
	out.Items, out.Omitted = boundItems(items, workerTranscriptBytes)
	prev := e.out
	prev.Revision = 0
	if !e.shown || !reflect.DeepEqual(prev, out) {
		out.Revision = transcriptRevisions.Add(1)
		e.out = out
	}
	e.shown = true
}

// boundItems keeps the newest items whose approximate encoded size fits in
// limit; at least the last item is kept, with its text clipped if needed.
func boundItems(items []view.Item, limit int) ([]view.Item, int) {
	size := 0
	start := len(items)
	for start > 0 {
		n := itemSize(items[start-1])
		if size+n > limit && start < len(items) {
			break
		}
		size += n
		start--
	}
	kept := items[start:]
	if len(kept) == 1 && size > limit {
		last := kept[0]
		last.Text = clipTail(last.Text, limit/2)
		last.Thinking = clipTail(last.Thinking, limit/8)
		if len(last.Arguments)+len(last.Details) > limit/4 {
			last.Arguments, last.Details = nil, nil
		}
		last.Images = nil
		kept = []view.Item{last}
	}
	if len(kept) == 0 {
		kept = nil
	}
	return kept, start
}

func itemSize(v view.Item) int {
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
