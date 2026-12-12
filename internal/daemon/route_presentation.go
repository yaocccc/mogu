package daemon

import "github.com/yaocccc/mogu/internal/daemon/catalog"

// Presentation is advisory. Never consult the filesystem or the delivery ledger
// on a stream patch. Dispatch still performs its own authorization checks.
type presentationKey struct {
	id, cwd string
	epoch   uint64
}
type presentationCache struct {
	key                   presentationKey
	ready, loading, cwdOK bool
	reads                 uint64
}

func (h *handle) presentationEvidence() *presentationCache {
	r := &h.routes
	c := &r.presentation
	k := presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: r.epoch}
	if c.key != k {
		c.key = k
		c.ready = false
		r.deliveryChecked = false
	}
	if !c.loading && !r.deliveryChecked && k.id != "" {
		r.deliveryChecked = true
		c.loading = true
		c.reads++
		h.ops.Go(func() {
			ok := validExecutionCWD(k.cwd)
			blocked := h.s.index.CheckDelivery(h.s.ctx, k.id) != nil
			h.post(func() {
				c.loading = false
				if c.key == k && r.deliveryChecked {
					c.ready = true
					c.cwdOK = ok
					r.deliveryBlocked = blocked
				}
				h.publish()
			})
		})
	}
	return c
}

// A timeline reader has no coldMember. Its verified open segment identifies
// the owning instance; a reader alias must not imply write authority.
func (h *handle) presentationMember() catalog.Member {
	if h.timelineMembers != nil {
		ms := h.timelineMembers
		if current := h.routes.membership.Load(); current != nil {
			ms = *current
		}
		for _, m := range ms {
			if m.Key == h.routes.displayKey {
				return m
			}
		}
		return catalog.Member{}
	}
	return h.coldMember
}
func (h *handle) presentationWriterAvailable() bool {
	if h.routes.writer != nil || h.routes.membership.Load() != nil {
		return true
	}
	m := h.presentationMember()
	if m.Key.ID == "" || m.Availability != "available" {
		return false
	}
	i, e := h.s.backends.Writer(m.Instance)
	if e != nil || i.Kind != m.Key.Kind {
		return false
	}
	if d, ok := i.Driver.(interface{ DiscoveryNamespace() string }); ok && d.DiscoveryNamespace() != m.Key.Namespace {
		return false
	}
	return true
}
