package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config is the optional "notify" section of mogud.json. A nil Webhook
// disables notifications.
type Config struct {
	Webhook *WebhookConfig `json:"webhook,omitempty"`
}

type WebhookConfig struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Validate checks the configuration. Errors never include the URL or header
// values, which may carry credentials.
func (c Config) Validate() error {
	w := c.Webhook
	if w == nil {
		return nil
	}
	u, err := url.Parse(w.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" {
		return errors.New("notify.webhook.url must be an absolute http or https URL")
	}
	for k, v := range w.Headers {
		if !token(k) {
			return errors.New("notify.webhook.headers has an invalid header name")
		}
		switch http.CanonicalHeaderKey(k) {
		case "Host", "Content-Length", "Transfer-Encoding", "Connection":
			return errors.New("notify.webhook.headers cannot set " + http.CanonicalHeaderKey(k))
		}
		if strings.IndexFunc(v, func(r rune) bool { return r < 32 && r != '\t' || r == 127 }) >= 0 {
			return errors.New("notify.webhook.headers has an invalid value")
		}
	}
	return nil
}

func token(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c >= 0x7f || strings.IndexByte(`"(),/:;<=>?@[\]{}`, c) >= 0 {
			return false
		}
	}
	return true
}

const (
	queueSize = 64
	workers   = 2
	timeout   = 10 * time.Second
)

// Dispatcher posts events asynchronously through a bounded queue. It never
// retries, persists or follows redirects. A nil Dispatcher discards events.
type Dispatcher struct {
	ctx     context.Context
	host    string
	url     string
	headers http.Header
	client  *http.Client
	queue   chan Event
	wg      sync.WaitGroup
	logf    func(string, ...any)
}

// New starts delivery workers bound to ctx. It returns nil when no
// notification target is configured (or the configuration is invalid;
// callers validate first).
func New(ctx context.Context, cfg Config, hostname string) *Dispatcher {
	if cfg.Webhook == nil || cfg.Validate() != nil {
		return nil
	}
	h := http.Header{}
	for k, v := range cfg.Webhook.Headers {
		h.Set(k, v)
	}
	if h.Get("Content-Type") == "" {
		h.Set("Content-Type", "application/json")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxConnsPerHost = workers
	d := &Dispatcher{
		ctx: ctx, host: hostname, url: cfg.Webhook.URL, headers: h,
		client: &http.Client{Transport: tr, Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		queue: make(chan Event, queueSize), logf: log.Printf,
	}
	d.wg.Add(workers)
	for range workers {
		go d.work()
	}
	return d
}

// Send stamps and enqueues e without blocking; a full queue drops it.
func (d *Dispatcher) Send(e Event) {
	if d == nil || d.ctx.Err() != nil {
		return
	}
	e.Version = Version
	e.ID = newID()
	e.Timestamp = time.Now().UnixMilli()
	e.Source = Source{Name: d.host}
	select {
	case d.queue <- e:
	default:
		d.logf("mogud: notify: queue full, dropped %s event %s", e.Event, e.ID)
	}
}

// Wait blocks until the workers have exited after the context ended.
func (d *Dispatcher) Wait() {
	if d != nil {
		d.wg.Wait()
		d.client.CloseIdleConnections()
	}
}

func (d *Dispatcher) work() {
	defer d.wg.Done()
	for {
		select {
		case <-d.ctx.Done():
			return
		case e := <-d.queue:
			if err := d.post(e); err != nil {
				d.logf("mogud: notify: %s event %s not delivered: %v", e.Event, e.ID, err)
			}
		}
	}
}

// post delivers one event. Returned errors are safe to log: they never carry
// the URL, headers or body.
func (d *Dispatcher) post(e Event) error {
	body, err := encode(e)
	if err != nil {
		return errors.New("encode failed")
	}
	req, err := http.NewRequestWithContext(d.ctx, http.MethodPost, d.url, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid request")
	}
	req.Header = d.headers.Clone()
	// Without GetBody the transport cannot replay the POST, even when the
	// configured headers include an Idempotency-Key.
	req.GetBody = nil
	resp, err := d.client.Do(req)
	if err != nil {
		var ue *url.Error
		switch {
		case d.ctx.Err() != nil:
			return errors.New("daemon shutting down")
		case errors.As(err, &ue) && ue.Timeout():
			return errors.New("request timed out")
		default:
			return errors.New("request failed")
		}
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return errors.New("HTTP status " + strconv.Itoa(resp.StatusCode))
	}
	return nil
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
