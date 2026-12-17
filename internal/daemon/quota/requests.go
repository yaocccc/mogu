package quota

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

const QueryTimeout = 15 * time.Second

// NewHTTPClient limits every phase and never forwards account credentials
// to a proxy or redirect target.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: QueryTimeout,
			IdleConnTimeout: 90 * time.Second, MaxIdleConns: 2, MaxIdleConnsPerHost: 1, ForceAttemptHTTP2: true,
		},
		Timeout:       QueryTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Requests permits only the latest live fetch to update its account cache.
// Close also waits for any superseded transports still releasing resources.
type Requests struct {
	mu      sync.Mutex
	pending sync.WaitGroup
	active  *Request
	closed  bool
}

type Request struct {
	context.Context
	owner  *Requests
	cancel context.CancelFunc
}

func (q *Requests) Begin(parent context.Context, timeout time.Duration) *Request {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return nil
	}
	if q.active != nil {
		q.active.cancel()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	q.active = &Request{ctx, q, cancel}
	q.pending.Add(1)
	return q.active
}

func (r *Request) Finish() {
	r.cancel()
	q := r.owner
	q.mu.Lock()
	if q.active == r {
		q.active = nil
	}
	q.mu.Unlock()
	q.pending.Done()
}

func (q *Requests) Cancel() {
	q.mu.Lock()
	if q.active != nil {
		q.active.cancel()
	}
	q.mu.Unlock()
}

func (q *Requests) Close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.Cancel()
	q.pending.Wait()
}
