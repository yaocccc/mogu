package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// Host-initiated pairing, client side. The daemon host opens a pairing
// window and hands out a short-lived invite; the client sends it on a
// dedicated WebSocket (".../pair") and receives a six-digit check code that
// both sides display. Only after the host approves that code does the same
// connection carry the device credential. No bearer, query or cookie is sent:
// the invite travels only in the first frame, and only over wss://, or over
// ws:// to this machine's loopback interface or to a private IPv4 address
// (private.go).

// CredentialPrefix starts every device credential issued by pairing.
const CredentialPrefix = "mogu_dev_"

const (
	pairSegment        = "pair"
	pairReadLimit      = 4096
	pairSetupTimeout   = 15 * time.Second // connect, TLS, upgrade and the pending reply
	pairMaxDuration    = 3 * time.Minute  // the whole exchange, approval included
	maxInviteBytes     = 256
	maxPairLabelRunes  = 64
	maxCredentialBytes = 512
	minCredentialBytes = 16 // after the prefix
	maxDeviceIDBytes   = 128
)

// Errors returned by PairDaemon and PairingURL. Their text is fixed: it never
// quotes the address, the invite, the label or anything the peer sent.
var (
	// ErrPairAddress: not wss://, or ws:// to a host that is neither
	// loopback nor a private IPv4 literal, or the address carries
	// credentials, a query or a fragment.
	ErrPairAddress = errors.New("pairing needs wss://, or ws:// to a loopback or private IPv4 address (10/8, 172.16/12, 192.168/16), without credentials, query or fragment")
	// ErrPairInput: the invite or label is malformed, or no pending callback.
	ErrPairInput = errors.New("invalid pairing invite or label")
	// ErrPairUnreachable: no pairing WebSocket could be established
	// (including a refused redirect).
	ErrPairUnreachable = errors.New("daemon unreachable for pairing")
	// ErrPairRejected: the daemon refused, the host denied or cancelled, or
	// the pairing connection ended before approval.
	ErrPairRejected = errors.New("pairing was not approved")
	// ErrPairProtocol: the peer replied out of order or with invalid data.
	ErrPairProtocol = errors.New("pairing protocol error")
	// ErrPairTimeout: the daemon did not answer or approve in time.
	ErrPairTimeout = errors.New("pairing timed out")
)

// pairRootCAs overrides the system roots for wss:// (tests only).
var pairRootCAs *x509.CertPool

// PairingURL returns the pairing endpoint for a daemon address: the last
// path segment is replaced by "pair" ("/ws" → "/pair", "/foo/ws" →
// "/foo/pair", an empty or root path → "/pair"). It accepts only wss://, or
// ws:// whose host is a literal loopback IP, "localhost" or a private IPv4
// literal, and rejects user info, query, fragment, encoded paths and control
// characters.
func PairingURL(address string) (string, error) {
	u, _, err := pairingTarget(address)
	if err != nil {
		return "", err
	}
	return u, nil
}

// pairingTarget is PairingURL that also reports which peer a plain ws://
// connection must reach.
func pairingTarget(address string) (string, peerRule, error) {
	u, peer, err := checkedAddress(address)
	if err != nil {
		return "", peerRule{}, err
	}
	path := strings.TrimRight(u.Path, "/")
	if i := strings.LastIndex(path, "/"); i >= 0 {
		path = path[:i+1] + pairSegment
	} else {
		path = "/" + pairSegment
	}
	u.Path = path
	return u.String(), peer, nil
}

// checkedAddress validates a daemon address for any TCP connection that
// carries a secret: wss://, or ws:// to a literal loopback IP or
// "localhost", or to a private IPv4 literal (private.go); no user info,
// query, fragment, encoded path or control characters. It returns the URL
// with scheme and host lower-cased and only scheme, host and path set, and
// the peer a plain ws:// connection must reach.
func checkedAddress(address string) (*url.URL, peerRule, error) {
	if address == "" || strings.ContainsAny(address, "?#@\\") {
		return nil, peerRule{}, ErrPairAddress
	}
	for _, r := range address {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == utf8.RuneError {
			return nil, peerRule{}, ErrPairAddress
		}
	}
	u, err := url.Parse(address)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return nil, peerRule{}, ErrPairAddress
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if (scheme != "ws" && scheme != "wss") || host == "" || strings.HasSuffix(u.Host, ":") {
		return nil, peerRule{}, ErrPairAddress
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return nil, peerRule{}, ErrPairAddress
		}
	}
	var peer peerRule
	if scheme == "ws" {
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			peer.loopback = true
		} else if peer.exact = privateTarget(u); peer.exact == "" {
			return nil, peerRule{}, ErrPairAddress
		}
	}
	for _, r := range u.Path {
		if unicode.IsControl(r) {
			return nil, peerRule{}, ErrPairAddress
		}
	}
	return &url.URL{Scheme: scheme, Host: strings.ToLower(u.Host), Path: u.Path}, peer, nil
}

// pairRequest is the first and only client frame.
type pairRequest struct {
	Invite string `json:"invite"`
	Label  string `json:"label"`
}

// pairReply is a daemon frame on the pairing connection. Unknown fields are
// ignored so the exchange can grow.
type pairReply struct {
	State      string `json:"state"`
	Check      string `json:"check,omitempty"`
	ExpiresAt  int64  `json:"expiresAt,omitempty"`
	Credential string `json:"credential,omitempty"`
	DeviceID   string `json:"deviceId,omitempty"`
}

// PairDaemon redeems a host-issued invite at address. It sends only the
// invite and label, in the first frame of a WebSocket to PairingURL(address):
// never a bearer, query, cookie, discovered or environment credential. When
// the daemon accepts the invite, onPending receives the six-digit check code
// to show the user, who compares it with the host. The credential is
// accepted only afterwards, on the same connection, once the host approved.
// onPending runs synchronously and must not block; it is required.
//
// Cancelling ctx returns ctx.Err() promptly. Redirects and proxies are never
// followed, and the connection is always closed before PairDaemon returns.
func PairDaemon(ctx context.Context, address, invite, label string, onPending func(check string)) (string, error) {
	target, peer, err := pairingTarget(address)
	if err != nil {
		return "", ErrPairAddress
	}
	if onPending == nil || !validInvite(invite) || !validPairLabel(label) {
		return "", ErrPairInput
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, pairMaxDuration)
	defer cancel()
	fail := func(err error) (string, error) {
		switch {
		case parent.Err() != nil:
			return "", parent.Err()
		case ctx.Err() != nil:
			return "", ErrPairTimeout
		}
		return "", err
	}

	// The dial context outlives the handshake: setup time is bounded by the
	// transport's own timeouts and the pending read below.
	ws, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPClient: pairHTTPClient(peer), HTTPHeader: http.Header{}})
	if err != nil {
		if resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return fail(ErrPairRejected)
		}
		if errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
			return fail(ErrPairTimeout)
		}
		return fail(ErrPairUnreachable)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(pairReadLimit)

	setup, setupDone := context.WithTimeout(ctx, pairSetupTimeout)
	defer setupDone()
	first, err := json.Marshal(pairRequest{Invite: invite, Label: strings.TrimSpace(label)})
	if err != nil {
		return fail(ErrPairInput)
	}
	if err := ws.Write(setup, websocket.MessageText, first); err != nil {
		return fail(readFailure(setup, ErrPairRejected))
	}

	pending, err := readPair(setup, ws)
	if err != nil {
		return fail(readFailure(setup, err))
	}
	switch {
	case pending.State != "pending":
		if pending.State == "approved" {
			return fail(ErrPairProtocol) // a credential before the check code
		}
		return fail(ErrPairRejected)
	case !validCheck(pending.Check) || pending.ExpiresAt <= 0 || pending.Credential != "" || pending.DeviceID != "":
		return fail(ErrPairProtocol)
	}
	setupDone()
	onPending(pending.Check)

	done, err := readPair(ctx, ws)
	if err != nil {
		return fail(readFailure(ctx, err))
	}
	switch {
	case done.State == "pending":
		return fail(ErrPairProtocol)
	case done.State != "approved":
		return fail(ErrPairRejected)
	case !validCredential(done.Credential) || !validDeviceID(done.DeviceID):
		return fail(ErrPairProtocol)
	}
	return done.Credential, nil
}

// readPair reads one text frame and decodes it. Decoding problems are
// protocol errors; connection errors are returned as ErrPairRejected.
func readPair(ctx context.Context, ws *websocket.Conn) (pairReply, error) {
	var r pairReply
	kind, data, err := ws.Read(ctx)
	if err != nil {
		return r, ErrPairRejected
	}
	if kind != websocket.MessageText || json.Unmarshal(data, &r) != nil {
		return r, ErrPairProtocol
	}
	return r, nil
}

// readFailure turns an expired step deadline into ErrPairTimeout.
func readFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ErrPairTimeout
	}
	return err
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// pairHTTPClient never uses a proxy, a cookie jar, keep-alives or redirects.
// For plain ws:// every connection must reach a loopback address, or exactly
// the private IP:port of the address, checked on the resolved peer, so
// "localhost" cannot resolve elsewhere.
func pairHTTPClient(peer peerRule) *http.Client {
	d := &net.Dialer{Timeout: pairSetupTimeout}
	switch {
	case peer.loopback:
		d.Control = requireLoopback
	case peer.exact != "":
		d.Control = requireExact(peer.exact)
	}
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            d.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pairRootCAs},
		TLSHandshakeTimeout:    pairSetupTimeout,
		ResponseHeaderTimeout:  pairSetupTimeout,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 16 << 10,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func requireLoopback(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrPairAddress
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return ErrPairAddress
	}
	return nil
}

// validInvite accepts 1–256 visible ASCII characters.
func validInvite(s string) bool {
	if s == "" || len(s) > maxInviteBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// validPairLabel accepts an optional short label without control, format
// (bidi) or separator characters other than plain spaces.
func validPairLabel(s string) bool {
	s = strings.TrimSpace(s)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxPairLabelRunes {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.In(r, unicode.Zl, unicode.Zp) || (unicode.IsSpace(r) && r != ' ') {
			return false
		}
	}
	return true
}

func validCheck(s string) bool {
	if len(s) != 6 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// validCredential: the prefix, then URL-safe base64 characters.
func validCredential(s string) bool {
	rest, ok := strings.CutPrefix(s, CredentialPrefix)
	if !ok || len(s) > maxCredentialBytes || len(rest) < minCredentialBytes {
		return false
	}
	return urlSafe(rest)
}

func validDeviceID(s string) bool {
	return s != "" && len(s) <= maxDeviceIDBytes && urlSafe(s)
}

func urlSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
