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
	"unicode/utf8"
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
	ctx     context.Context
	client  *http.Client
	owned   bool // the transport was created here and may be closed here
	proxied bool // the host's proxy resolves and dials: only the URL is checked here
	queue   chan request
	wg      sync.WaitGroup
	logf    func(string, ...any)
}

type request struct {
	url  string
	body []byte
}

// New starts delivery workers bound to ctx. A nil transport uses a private
// one that ignores environment proxy settings. Without proxy it refuses to
// connect to any address that is not public, checked on the dialed IP so DNS
// cannot redirect a request to the host's network. With proxy (the host's
// explicit choice, see ParseProxy) every request goes through it: the proxy
// resolves and dials the destination, so that check is the proxy's to make.
// A non-nil transport (tests) is only borrowed, ignores proxy and skips the
// dial check. URLs are validated in every case.
func New(ctx context.Context, transport http.RoundTripper, proxy *url.URL) *Dispatcher {
	owned := transport == nil
	if owned {
		transport = newTransport(proxy)
	}
	d := &Dispatcher{
		ctx: ctx, owned: owned, proxied: owned && proxy != nil,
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

var errProxy = errors.New("proxy must be an http, https, socks5 or socks5h URL with a host and a port, without credentials, path or query")

// ParseProxy checks the host's proxy for plugin HTTP: scheme, host and port
// only. Credentials are not supported, and errors never quote the value. An
// empty value means no proxy.
func ParseProxy(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > MaxURL || u.Opaque != "" || u.User != nil || u.Hostname() == "" ||
		u.Path != "" && u.Path != "/" || strings.ContainsAny(raw, "?#") {
		return nil, errProxy
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errProxy
	}
	if n, err := strconv.Atoi(u.Port()); err != nil || n < 1 || n > 65535 {
		return nil, errProxy
	}
	if _, _, err := net.SplitHostPort(u.Host); err != nil { // as the dialer will split it
		return nil, errProxy
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

func newTransport(proxy *url.URL) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxConnsPerHost = workers
	dialer := &net.Dialer{Timeout: timeout}
	if proxy != nil {
		// Only the proxy is dialed from here, and it may be on loopback or a
		// private network. Never the environment's: NO_PROXY would dial
		// destinations directly, without the check below.
		tr.Proxy = http.ProxyURL(proxy)
		if proxy.Scheme == "https" {
			// CONNECT is written as HTTP/1.1 whatever the proxy's TLS
			// negotiated, so offer nothing else: not HTTP/2, and not the ALPN
			// list the clone inherited.
			tr.Protocols = new(http.Protocols)
			tr.Protocols.SetHTTP1(true)
			tr.TLSClientConfig = nil
		}
	} else {
		tr.Proxy = nil // an environment proxy would dial on our behalf, bypassing the IP check
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !publicAddr(ap.Addr()) {
				return errBlocked
			}
			return nil
		}
	}
	tr.DialContext = dialer.DialContext
	return tr
}

// Post reports whether the JSON body was queued for rawURL, not whether it
// was delivered. Invalid URLs and bodies are rejected without logging.
func (d *Dispatcher) Post(rawURL string, body []byte) bool {
	if d == nil || d.ctx.Err() != nil || len(body) > MaxBody || !json.Valid(body) || checkURL(rawURL, d.proxied) != nil {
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
// credentials or a fragment, whose host is a public IP literal or a name
// that is not localhost and does not end in a number. Names are checked
// again on the dialed IP.
func CheckURL(raw string) error { return checkURL(raw, false) }

// checkURL is CheckURL. With proxied nothing checks the dialed IP, so the
// host must also be ASCII: the HTTP client maps other characters to ASCII
// (IDNA) after this check, which can spell localhost or an IP literal.
func checkURL(raw string, proxied bool) error {
	if len(raw) > MaxURL {
		return errBlocked
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil ||
		strings.Contains(raw, "#") || u.Hostname() == "" {
		return errBlocked
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errBlocked
	}
	if proxied && strings.ContainsFunc(host, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return errBlocked
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return errBlocked
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicAddr(ip) {
			return errBlocked
		}
	} else if numeric(host[strings.LastIndexByte(host, '.')+1:]) {
		// 127.1, 2130706433 or 0x7f.0.0.1: no public name ends in a number,
		// and some resolvers read these as IPv4 addresses.
		return errBlocked
	}
	return nil
}

// numeric reports whether a lower-case host label is a decimal, octal or
// hexadecimal number as inet_aton reads one.
func numeric(label string) bool {
	if hex, ok := strings.CutPrefix(label, "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") == ""
	}
	return label != "" && strings.Trim(label, "0123456789") == ""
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
			if d.owned {
				// The transport dials apart from the request and gives a SOCKS
				// handshake no deadline. This also ends a dial nobody waits
				// for, which would otherwise hold one of the destination's
				// connections for as long as the proxy stays silent.
				d.client.CloseIdleConnections()
			}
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
