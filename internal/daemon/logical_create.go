package daemon

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

type createdReader interface {
	CreatedMetadata(context.Context, string, string, string, os.FileInfo) (driver.Metadata, bool, error)
}
type piCreation struct {
	handoff                bool // only this path needs to follow a provisional Pi ID without a client creationId
	op, rel, instance, cwd string
	creator                *peer
	reader                 createdReader
	nextProbe              time.Time
	lastSize               int64
}

// Routed creation must complete the actual Pi start/settings result before
// releasing the per-creationId slot. The legacy actor (and its native lease)
// remains the writer. Do not hold the filesystem mutex across native RPC.
func (s *Server) createRoutedPi(p *peer, v proto.SessionNewParams, first string) (opened proto.SessionOpened, resultErr error) {
	cmds, err := draftSettings(v)
	if err != nil {
		return proto.SessionOpened{}, err
	}
	h, err := s.reserveRoutedPi(p, v, first)
	if err != nil {
		return proto.SessionOpened{}, err
	}
	defer func() { resultErr = s.recordCreateResult(v, resultErr) }()
	type result struct {
		info proto.SessionInfo
		err  error
	}
	done := make(chan result, 1)
	if !h.post(func() {
		finish := func(err error) {
			if err != nil {
				if h.client != nil {
					err = errors.Join(err, h.stop())
				}
				h.retire("failed")
			}
			s.changed()
			done <- result{h.snapshot.Meta.SessionInfo, err}
		}
		h.ensureLive(func(err error) {
			if err != nil {
				finish(err)
				return
			}
			h.applySettings(cmds, finish, func() { done <- result{err: logicalUnavailable("creation_unknown")} })
		})
	}) {
		h.creationNotDispatched()
		return proto.SessionOpened{}, logicalUnavailable("writer_closed")
	}
	select {
	case r := <-done:
		return proto.SessionOpened{Session: r.info}, r.err
	case <-s.ctx.Done():
		return proto.SessionOpened{}, s.ctx.Err()
	}
}

func (s *Server) reserveRoutedPi(p *peer, v proto.SessionNewParams, first string) (*handle, error) {
	s.disk.Lock()
	defer s.disk.Unlock()
	file, err := rpc.NewSessionPath(s.cfg.AgentDir, v.Cwd)
	if err != nil {
		return nil, err
	}
	file, err = s.sessionPath(file, true)
	if err != nil {
		return nil, err
	}
	h := newHandle(s, file, v.Cwd)
	h.routes.first = first
	h.created = true
	if err := h.reserveCreation(p, v); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.ctx.Err() != nil || s.files[file] != nil {
		s.mu.Unlock()
		h.creationNotDispatched()
		return nil, logicalUnavailable("writer_unavailable")
	}
	s.wg.Add(1)
	s.handles[h.id], s.files[file] = h, h
	s.legacyBlocked[h.id] = h.routes.selected != ""
	s.mu.Unlock()
	go h.loop()
	return h, nil
}

// Reserve before publishing the handle or passing its path to a subprocess.
func (h *handle) reserveCreation(p *peer, v proto.SessionNewParams) error {
	i, l, ok := h.s.legacyInstance()
	if !ok {
		return logicalUnavailable("not_legacy_pi")
	}
	r, ok := l.(createdReader)
	if !ok {
		return logicalUnavailable("unverified_identity")
	}
	if _, err := os.Lstat(h.file); !errors.Is(err, os.ErrNotExist) {
		return logicalUnavailable("path_in_use")
	}
	rel, err := filepath.Rel(l.DiscoveryNamespace(), h.file)
	if err != nil {
		return err
	}
	c := &piCreation{handoff: h.routes.first != "", op: rand.Text(), rel: rel, instance: i.ID, cwd: h.state.Cwd, creator: p, reader: r}
	if v.CreationID != "" {
		c.op = v.CreationID
	}
	intent := catalog.Intent{OperationID: c.op, Instance: c.instance, Kind: "pi", Namespace: l.DiscoveryNamespace(), CWD: c.cwd, ReservedPath: rel}
	var d catalog.CreateDecision
	if v.CreationID != "" {
		ctx := p.ctx
		if h.routes.first != "" {
			ctx = h.s.ctx
		}
		d, err = h.s.index.BeginClientCreate(ctx, intent, clientCreateRequest(v))
	} else {
		d, err = h.s.index.BeginCreate(p.ctx, intent)
	}
	if err != nil {
		return err
	}
	if !d.Dispatch {
		return logicalUnavailable("identity_pending")
	}
	h.creation = c
	if v.RouteID != "" {
		row, e := h.s.index.SelectRoute(h.s.ctx, d.ID, v.RouteID, v.Thinking, d.SelectionVersion)
		if e != nil {
			h.creationNotDispatched()
			return e
		}
		h.logicalID = d.ID
		h.setSelection(row)
	}
	return nil
}

// Called only when the start job was never sent to the actor. Once it was
// handed over, a failure or disconnect must leave ambiguous evidence intact.
func (h *handle) creationNotDispatched() {
	if h.creation == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(h.s.ctx), time.Second)
	defer cancel()
	if err := h.s.index.EndUnsentCreate(ctx, h.creation.op); err != nil {
		h.s.mu.Lock()
		h.s.cleanupErr = errors.Join(h.s.cleanupErr, err)
		h.s.mu.Unlock()
	}
}

// Only called on the actor after a snapshot from this subprocess passed
// QuerySnapshot's get_state ID/path checks, never from a scan or a prompt ACK.
func (h *handle) confirmCreation() error {
	c := h.creation
	if c == nil {
		return nil
	}
	if h.client == nil || h.state.File != h.file || filepath.Clean(h.state.Cwd) != c.cwd {
		return logicalUnavailable("unverified_identity")
	}
	st, err := os.Lstat(h.file)
	if err != nil {
		return err
	}
	m, ready, err := c.reader.CreatedMetadata(h.s.ctx, c.rel, h.state.ID, c.cwd, h.selected)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		// The native header itself is being appended. Keep the fence and
		// lease; no writer command or association is authorized by this.
		c.lastSize = st.Size()
		c.nextProbe = time.Now().Add(time.Second)
		return nil
	}
	if err != nil {
		return err
	}
	// Pi also appends model/thinking settings to an otherwise empty draft.
	// Keep its operation private until the native projection has a turn;
	// otherwise closing it would leave a published, already-deleted shell.
	if ready {
		ready = false
		for _, item := range h.state.Items {
			if item.Role == "user" || item.Role == "assistant" {
				ready = true
				break
			}
		}
	}
	if !ready {
		c.lastSize = st.Size()
		c.nextProbe = time.Now().Add(time.Second)
		return nil
	}
	v, err := h.s.index.CommitCreate(h.s.ctx, c.op, c.instance, m)
	if err != nil {
		return err
	}
	h.s.mu.Lock()
	h.logicalID = v.ID
	h.s.byLogical[v.ID] = h
	h.creation = nil
	h.s.mu.Unlock()
	h.source, h.availability = c.instance, "available"
	h.s.changed()
	return nil
}

// An append need not coincide with a native event. Only an unpublished,
// live draft has this timer. Do not poll get_state while the file is empty.
func (h *handle) pollCreation(now time.Time) {
	c := h.creation
	if c == nil || h.phase != proto.PhaseLive || now.Before(c.nextProbe) {
		return
	}
	c.nextProbe = now.Add(time.Second)
	st, err := os.Lstat(h.file)
	if err != nil || h.selected == nil || !os.SameFile(st, h.selected) {
		h.failed(logicalUnavailable("unverified_identity"))
		return
	}
	if st.Size() != c.lastSize && h.refreshing == 0 {
		h.requestRefresh(nil)
	}
}
