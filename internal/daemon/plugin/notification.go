package plugin

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
)

// A configured tgNotify callback can submit a message to one Telegram chat.
// Only the host knows the bot token and constructs the request URL.
type notificationHost struct {
	ctx       context.Context
	hostname  string
	transport http.RoundTripper
	seq       uint64 // under lifecycle; generation zero means no delivery
	current   atomic.Pointer[notificationDelivery]
}

type notificationDelivery struct {
	generation uint64
	events     map[string]bool
	config     telegramConfig
	dispatcher *notify.Dispatcher
	cancel     context.CancelFunc
}

// SetNotificationHost binds delivery before the first plugin load. Tests may
// inject a transport instead of making network requests.
func (m *Manager) SetNotificationHost(ctx context.Context, hostname string, transport http.RoundTripper) {
	m.notices.ctx, m.notices.hostname, m.notices.transport = ctx, hostname, transport
}

// NotificationGeneration pins a turn and its dialogs without retaining the queue.
func (m *Manager) NotificationGeneration() uint64 {
	if d := m.notices.current.Load(); d != nil {
		return d.generation
	}
	return 0
}

// NotificationSubscribed checks a specific event, or any subscription for "".
func (m *Manager) NotificationSubscribed(generation uint64, event string) bool {
	d := m.notices.current.Load()
	return d != nil && d.generation == generation && (event == "" || d.events[event])
}

type notice struct {
	host       *notificationHost
	generation uint64
	event      notify.Event
}

// EmitNotice enqueues one job per subscriber, never an HTTP request. Only
// the tgNotify job may carry the full event. The caller must not mutate it.
func (m *Manager) EmitNotice(generation uint64, e notify.Event) {
	data := map[string]string{"backend": e.Backend, "logicalId": e.Session.LogicalID}
	m.emit(e.Event, data, &notice{host: &m.notices, generation: generation, event: e})
}

// Prepare without starting workers: a failed commit leaves delivery untouched.
func (m *Manager) prepareNotification(p *instance, cfg telegramConfig) *notificationDelivery {
	if p == nil || len(p.events) == 0 || m.notices.ctx == nil || cfg.token == "" {
		return nil
	}
	events := make(map[string]bool, len(p.events))
	for name := range p.events {
		events[name] = true
	}
	return &notificationDelivery{config: cfg, events: events}
}

// Called under lifecycle, never under the lock used by event producers.
func (h *notificationHost) start(next *notificationDelivery) *notificationDelivery {
	if next == nil {
		return nil
	}
	old := h.current.Load()
	if old != nil && old.config == next.config && maps.Equal(old.events, next.events) {
		return old // preserve queued and in-flight requests on unrelated reloads
	}
	h.seq++
	next.generation = h.seq
	ctx, cancel := context.WithCancel(h.ctx)
	next.cancel = cancel
	url := "https://api.telegram.org/bot" + next.config.token + "/sendMessage"
	next.dispatcher = notify.New(ctx, url, h.hostname, h.transport)
	return next
}

func (d *notificationDelivery) stop() {
	if d != nil {
		d.cancel()
		d.dispatcher.Wait()
	}
}

type telegramConfig struct{ token, chat string }

var (
	telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	telegramChat  = regexp.MustCompile(`^(-?[1-9][0-9]*|@[A-Za-z0-9_]+)$`)
)

func decodeTelegramConfig(group map[string]any) (telegramConfig, error) {
	token, tokenOK := group["tg_token"].(string)
	chat, chatOK := group["tg_chat"].(string)
	if n, ok := group["tg_chat"].(json.Number); ok {
		chat, chatOK = n.String(), true
	}
	if len(group) != 2 || !tokenOK || !chatOK {
		return telegramConfig{}, errPluginConfig
	}
	if token == "" && chat == "" {
		return telegramConfig{}, nil
	}
	if !telegramToken.MatchString(token) || !telegramChat.MatchString(chat) {
		return telegramConfig{}, errPluginConfig
	}
	return telegramConfig{token: token, chat: chat}, nil
}
