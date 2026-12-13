package endpoint

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// ParseAddress checks the common syntax of daemon and Web UI addresses.
// The caller must still authorize the scheme, host and resolved peer.
// Never echo a rejected address: it may contain credentials.
func ParseAddress(raw string) (*url.URL, bool) {
	if strings.ContainsAny(raw, "\\\uFFFD") {
		return nil, false
	}
	u, ok := parseAddress(raw)
	if !ok || u.RawPath != "" {
		return nil, false
	}
	return u, true
}

// Bookmark allows the escaped paths accepted by older saved addresses.
// Connection setup still requires ParseAddress and its own transport policy.
func Bookmark(raw string) (string, bool) {
	u, ok := parseAddress(strings.TrimSpace(raw))
	if !ok || u.Scheme != "ws" && u.Scheme != "wss" || strings.ContainsFunc(u.Path, unicode.IsControl) {
		return "", false
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath(), true
}

func parseAddress(raw string) (*url.URL, bool) {
	if raw == "" || strings.ContainsAny(raw, "?#@") {
		return nil, false
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return nil, false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return nil, false
		}
	}
	return u, true
}

// PrivateIPv4 reports a canonical dotted IPv4 literal in 10/8, 172.16/12 or
// 192.168/16.
func PrivateIPv4(h string) bool {
	ip := net.ParseIP(h)
	return ip != nil && ip.To4() != nil && ip.To4().String() == h && ip.IsPrivate()
}

// UnixClient talks only to the given private socket. The HTTP host is
// never resolved. A redirect cannot send private credentials elsewhere.
func UnixClient(socket string) *http.Client {
	var d net.Dialer
	return &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return d.DialContext(ctx, "unix", socket)
			},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
