package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	queueSize = 64
	workers   = 2
	timeout   = 10 * time.Second
	// MaxURL bounds one request URL.
	MaxURL = 4096
)

// Dispatcher posts JSON asynchronously through a bounded queue. Each request
// names its own URL. It never retries, persists or follows redirects, and
// never returns a response body. A nil Dispatcher rejects posts.
type Dispatcher struct {
	ctx    context.Context
	client *http.Client
	owned  bool // the transport was created here and may be closed here
	queue  chan request
	wg     sync.WaitGroup
	logf   func(string, ...any)
}

type request struct {
	url  string
	body []byte
}

// New starts delivery workers bound to ctx. A nil transport uses a private
// one that ignores proxy settings and refuses to connect to any address that
// is not public, checked on the dialed IP so DNS cannot redirect a request
// to the host's network. A non-nil transport (tests) is only borrowed and
// skips that dial check; URLs are still validated.
func New(ctx context.Context, transport http.RoundTripper) *Dispatcher {
	owned := transport == nil
	if owned {
		transport = newTransport()
	}
	d := &Dispatcher{
		ctx: ctx, owned: owned,
		client: &http.Client{Transport: transport, Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		queue: make(chan request, queueSize), logf: log.Printf,
	}
	d.wg.Add(workers)
	for range workers {
		go d.work()
	}
	return d
}

var errBlocked = errors.New("destination not allowed")

func newTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // a proxy would dial on our behalf, bypassing the IP check
	tr.MaxConnsPerHost = workers
	dialer := &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !publicAddr(ap.Addr()) {
			return errBlocked
		}
		return nil
	}}
	tr.DialContext = dialer.DialContext
	return tr
}

// Post reports whether the JSON body was queued for rawURL, not whether it
// was delivered. Invalid URLs and bodies are rejected without logging.
func (d *Dispatcher) Post(rawURL string, body []byte) bool {
	if d == nil || d.ctx.Err() != nil || len(body) > MaxBody || !json.Valid(body) || CheckURL(rawURL) != nil {
		return false
	}
	select {
	case d.queue <- request{url: rawURL, body: bytes.Clone(body)}:
		return true
	default:
		d.logf("mogud: notify: queue full, dropped POST")
		return false
	}
}

// CheckURL accepts an absolute https URL of at most MaxURL bytes without
// credentials or a fragment, whose host is a name other than localhost or a
// public IP literal. Names are checked again on the dialed IP.
func CheckURL(raw string) error {
	if len(raw) > MaxURL {
		return errBlocked
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil ||
		strings.Contains(raw, "#") || u.Hostname() == "" {
		return errBlocked
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errBlocked
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return errBlocked
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil && !publicAddr(ip) {
		return errBlocked
	}
	return nil
}

var nonPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// publicAddr rejects loopback, private, link-local, multicast, unspecified,
// documentation, translation and other special-purpose addresses.
func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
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
		case r := <-d.queue:
			if err := d.post(r); err != nil {
				d.logf("mogud: notify: POST not delivered: %v", err)
			}
		}
	}
}

// post delivers one request. Returned errors are safe to log: they never
// carry the URL (or a credential in it) or the body.
func (d *Dispatcher) post(r request) error {
	req, err := http.NewRequestWithContext(d.ctx, http.MethodPost, r.url, bytes.NewReader(r.body))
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
		case errors.Is(err, errBlocked):
			return errBlocked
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
