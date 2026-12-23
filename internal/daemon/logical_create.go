package daemon

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type sessionCreation struct {
	handoff           bool // only this path needs to follow a provisional file ID without a client creationId
	op, instance, cwd string
	creator           *peer
	store             driver.DraftStore
	key               driver.NativeKey // authenticated response, independent of publication
	probing           bool
	nextProbe         time.Time
}

// canAdopt reports whether p is a reconnect from the original draft creator's
// device after the creator's connection closed.
func (c *sessionCreation) canAdopt(p *peer) bool {
	return c != nil && c.creator != p && c.creator.ctx.Err() != nil && c.creator.device == p.device
}

func (h *handle) draftMetadata(ctx context.Context) (driver.Metadata, error) {
	c, w := h.creation, h.routes.writer
	if c.store == nil || w == nil || w.Source().Key != c.key {
		return driver.Metadata{}, logicalUnavailable("unverified_identity")
	}
	m, _, err := c.store.InspectDraft(ctx, c.key, c.cwd)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return driver.Metadata{}, io.ErrUnexpectedEOF
	}
	if err != nil || c.key.ID != "" && m.Key != c.key {
		return driver.Metadata{}, logicalUnavailable("unverified_identity")
	}
	return m, nil
}

func (h *handle) publishCreation(ctx context.Context, m driver.Metadata) error {
	c := h.creation
	v, err := h.s.index.CommitCreate(ctx, c.op, c.instance, m)
	if err != nil {
		return err
	}
	h.attachCreation(v)
	return nil
}

func (h *handle) attachCreation(v catalog.Logical) {
	h.s.publishHandle(h, v.ID, h.creation.instance)
	h.s.changed()
}

// An append need not coincide with a native event. Only an unpublished,
// live draft has this timer.
func (h *handle) pollCreation(now time.Time) {
	c := h.creation
	if c == nil || h.phase != proto.PhaseLive || now.Before(c.nextProbe) {
		return
	}
	c.nextProbe = now.Add(time.Second)
	h.probeDraft()
}
