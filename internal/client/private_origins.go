package client

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/yaocccc/mogu/internal/endpoint"
)

// PrivateOriginsFile, in the client's state directory, lists the plain
// ws:// origins on a private network this user trusts with PINs and device
// credentials, e.g. ["ws://192.168.31.141:8888"]. Each entry is a literal
// RFC 1918 IPv4 address with an explicit port; the file must be a regular
// file with mode 0600 in a private directory. A missing file, or any problem
// with it, allows nothing beyond the defaults.
const PrivateOriginsFile = "private-ws-origins.json"

const (
	maxPrivateOriginsBytes = 4 << 10
	maxPrivateOrigins      = 16
)

// peerRule constrains the resolved peer of a plain ws:// connection: none
// for wss://, loopback, or exactly one IP:port from PrivateOriginsFile.
type peerRule struct {
	loopback bool
	exact    string // "a.b.c.d:port"
}

// privateOrigin parses one allow-list entry: exactly "ws://a.b.c.d:port"
// with a canonical RFC 1918 IPv4 address and port. It returns "a.b.c.d:port".
func privateOrigin(s string) (string, bool) {
	rest, ok := strings.CutPrefix(s, "ws://")
	if !ok {
		return "", false
	}
	host, port, err := net.SplitHostPort(rest)
	if err != nil || !privateIPv4(host) || rest != host+":"+port {
		return "", false
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return "", false
	}
	return host + ":" + port, true
}

// privateIPv4 reports a canonical dotted IPv4 literal in 10/8, 172.16/12 or
// 192.168/16.
func privateIPv4(h string) bool {
	ip := net.ParseIP(h)
	return ip != nil && ip.To4() != nil && ip.To4().String() == h && ip.IsPrivate()
}

// privateOrigins reads PrivateOriginsFile. Every failure yields nil: a
// missing, unsafe, oversized or malformed file allows nothing.
func privateOrigins() map[string]bool {
	dir, err := endpoint.StateDir()
	if err != nil {
		return nil
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil
	}
	path := filepath.Join(dir, PrivateOriginsFile)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > maxPrivateOriginsBytes {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	// The opened file must be the one checked above (no swap to a link).
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPrivateOriginsBytes+1))
	if err != nil || len(data) > maxPrivateOriginsBytes {
		return nil
	}
	var list []string
	if json.Unmarshal(data, &list) != nil || len(list) > maxPrivateOrigins {
		return nil
	}
	out := make(map[string]bool, len(list))
	for _, s := range list {
		hp, ok := privateOrigin(s)
		if !ok {
			return nil
		}
		out[hp] = true
	}
	return out
}

// privateTarget returns "a.b.c.d:port" when a ws:// URL's host (port 80 when
// omitted) is listed in PrivateOriginsFile, else "".
func privateTarget(u *url.URL) string {
	if !strings.EqualFold(u.Scheme, "ws") || !privateIPv4(u.Hostname()) {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return ""
	}
	hp := u.Hostname() + ":" + strconv.Itoa(n)
	if !privateOrigins()[hp] {
		return ""
	}
	return hp
}

// AllowedPrivateOrigin reports whether a ws:// address points at an origin
// listed in PrivateOriginsFile.
func AllowedPrivateOrigin(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.User == nil && privateTarget(u) != ""
}

var errPeer = errors.New("unexpected daemon peer")

// requireExact accepts only the resolved peer want ("a.b.c.d:port").
func requireExact(want string) func(string, string, syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return errPeer
		}
		ip := net.ParseIP(host)
		if ip == nil || ip.To4() == nil || ip.To4().String()+":"+port != want {
			return errPeer
		}
		return nil
	}
}
