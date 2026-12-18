package plugin

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
)

type notificationHost struct {
	ctx       context.Context
	hostname  string
	transport http.RoundTripper
	proxy     *url.URL // the host's explicit proxy for plugin HTTP, or nil
	seq       uint64   // under lifecycle; zero means no subscriptions
	current   atomic.Pointer[deliverySet]
}

// A turn pins the registry generation, not a queue. An unchanged plugin
// keeps receiving its turns across unrelated subscriptions and reloads.
type deliverySet struct {
	generation uint64
	byID       map[string]*notificationDelivery
}

type notificationDelivery struct {
	since      uint64
	events     map[string]bool
	dispatcher *notify.Dispatcher
	cancel     context.CancelFunc
}

func (s *deliverySet) get(id string) *notificationDelivery {
	if s == nil {
		return nil
	}
	return s.byID[id]
}

func (d *notificationDelivery) accepts(generation uint64, event string) bool {
	return d != nil && generation >= d.since && (event == "" || d.events[event])
}

// SetNotificationHost binds delivery before the first plugin load. A non-nil
// proxy carries every plugin request (see notify.New). Tests may inject a
// transport instead of making network requests.
func (m *Manager) SetNotificationHost(ctx context.Context, hostname string, transport http.RoundTripper, proxy *url.URL) {
	m.notices.ctx, m.notices.hostname, m.notices.transport, m.notices.proxy = ctx, hostname, transport, proxy
}

// NotificationGeneration pins a turn and its dialogs without retaining the queue.
func (m *Manager) NotificationGeneration() uint64 {
	if s := m.notices.current.Load(); s != nil {
		return s.generation
	}
	return 0
}

// NotificationSubscribed checks a specific event, or any subscription for "".
func (m *Manager) NotificationSubscribed(generation uint64, event string) bool {
	s := m.notices.current.Load()
	if s == nil || generation > s.generation {
		return false
	}
	for _, d := range s.byID {
		if d.accepts(generation, event) {
			return true
		}
	}
	return false
}

type notice struct {
	host       *notificationHost
	generation uint64
	payload    func() ([]byte, error)
}

func (n *notice) delivery(id, event string) *notificationDelivery {
	s := n.host.current.Load()
	if s == nil || n.generation > s.generation || n.host.ctx.Err() != nil {
		return nil
	}
	d := s.byID[id]
	if !d.accepts(n.generation, event) {
		return nil
	}
	return d
}

// EmitNotice queues jobs without encoding on the session actor. Share the
// immutable event bytes (and ID and timestamp), but never the Lua tables.
func (m *Manager) EmitNotice(generation uint64, e notify.Event) {
	data := map[string]string{"backend": e.Backend, "logicalId": e.Session.LogicalID}
	m.emit(e.Event, data, &notice{
		host: &m.notices, generation: generation,
		payload: sync.OnceValues(func() ([]byte, error) {
			return notify.Payload(e, m.notices.hostname)
		}),
	})
}

// Called under lifecycle after commit, before taking the publication lock.
// A retained VM may keep a live queue, but cannot restart a revoked one.
func (m *Manager) prepareNotifications(next map[string]*instance, revoke map[string]bool) *deliverySet {
	h := &m.notices
	if h.ctx == nil || len(next) == 0 {
		return nil
	}
	old := h.current.Load()
	generation := h.seq
	deliveries := make(map[string]*notificationDelivery)
	for id, p := range next {
		if len(p.payloads) == 0 || revoke[id] {
			continue
		}
		d, prev := old.get(id), m.active[id]
		if prev != p && (d == nil || prev.scriptHash != p.scriptHash ||
			prev.groupHash != p.groupHash || !maps.Equal(d.events, p.payloads)) {
			generation = h.seq + 1
			ctx, cancel := context.WithCancel(h.ctx)
			d = &notificationDelivery{
				since: generation, events: p.payloads,
				dispatcher: notify.New(ctx, h.transport, h.proxy), cancel: cancel,
			}
		}
		if d != nil {
			deliveries[id] = d
		}
	}
	if len(deliveries) == 0 {
		return nil
	}
	h.seq = generation
	return &deliverySet{generation: generation, byID: deliveries}
}

// Cancel all retiring queues before waiting for any one of them.
func (s *deliverySet) stopExcept(next *deliverySet) {
	if s == nil {
		return
	}
	for id, d := range s.byID {
		if d != next.get(id) {
			d.cancel()
		}
	}
	for id, d := range s.byID {
		if d != next.get(id) {
			d.dispatcher.Wait()
		}
	}
}
