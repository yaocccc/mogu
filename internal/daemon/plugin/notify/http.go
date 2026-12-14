package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const (
	queueSize = 64
	workers   = 2
	timeout   = 10 * time.Second
)

// Dispatcher posts JSON asynchronously through a bounded queue to one fixed
// URL. It never retries, persists or follows redirects. A nil Dispatcher
// rejects posts.
type Dispatcher struct {
	ctx    context.Context
	host   string
	url    string
	client *http.Client
	owned  bool // the transport was created here and may be closed here
	queue  chan []byte
	wg     sync.WaitGroup
	logf   func(string, ...any)
}

// New starts delivery workers bound to ctx. The URL (which may embed a
// credential) is fixed by the caller and never logged. A nil transport uses
// a private clone of the default one; a non-nil transport (tests) is only
// borrowed. New returns nil for a URL that is not absolute http or https.
func New(ctx context.Context, target string, hostname string, transport http.RoundTripper) *Dispatcher {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" {
		return nil
	}
	owned := transport == nil
	if owned {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.MaxConnsPerHost = workers
		transport = tr
	}
	d := &Dispatcher{
		ctx: ctx, host: hostname, url: target, owned: owned,
		client: &http.Client{Transport: transport, Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		queue: make(chan []byte, queueSize), logf: log.Printf,
	}
	d.wg.Add(workers)
	for range workers {
		go d.work()
	}
	return d
}

// Payload creates the standard event for the Lua callback. This does not
// queue a request: the plugin chooses whether and what to post.
func (d *Dispatcher) Payload(e Event) ([]byte, error) {
	if d == nil || d.ctx.Err() != nil {
		return nil, errors.New("notification transport unavailable")
	}
	e.Version = Version
	e.ID = newID()
	e.Timestamp = time.Now().UnixMilli()
	e.Source = Source{Name: d.host}
	return encode(e)
}

// Post reports whether the JSON body was queued, not whether it was delivered.
func (d *Dispatcher) Post(body []byte) bool {
	if d == nil || d.ctx.Err() != nil || len(body) > MaxBody || !json.Valid(body) {
		return false
	}
	select {
	case d.queue <- bytes.Clone(body):
		return true
	default:
		d.logf("mogud: notify: queue full, dropped POST")
		return false
	}
}

// Wait blocks until the workers have exited after the context ended.
func (d *Dispatcher) Wait() {
	if d != nil {
		d.wg.Wait()
		if d.owned {
			d.client.CloseIdleConnections()
		}
	}
}

func (d *Dispatcher) work() {
	defer d.wg.Done()
	for {
		select {
		case <-d.ctx.Done():
			return
		case body := <-d.queue:
			if err := d.post(body); err != nil {
				d.logf("mogud: notify: POST not delivered: %v", err)
			}
		}
	}
}

// post delivers one request. Returned errors are safe to log: they never
// carry the URL (or a credential in it) or the body.
func (d *Dispatcher) post(body []byte) error {
	req, err := http.NewRequestWithContext(d.ctx, http.MethodPost, d.url, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid request")
	}
	req.Header.Set("Content-Type", "application/json")
	// Without GetBody the transport cannot replay the POST.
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
