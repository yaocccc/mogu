package main

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

// maxListen caps explicitly requested TCP listen addresses.
const maxListen = 8

var errListenHost = errors.New("mogud listens only on loopback (127.0.0.1, ::1, localhost) or on literal private IPv4 addresses " +
	"(10/8, 172.16/12, 192.168/16); for anything else put a trusted HTTPS/WSS reverse proxy or an SSH tunnel in front of it")

// plainPrivateNote is printed when a listener is on a private network
// address rather than loopback.
const plainPrivateNote = "Note: ws:// on a private network address. Mogu encrypts the connection, but metadata stays visible " +
	"and an http:// WebUI can be altered in transit: use it only on a trusted private network."

type listenSpec struct {
	addr  string
	trust bool // allow the embedded Web UI on this listener without pairing
}

// A private-only listen list in mogud.json extends the default loopback
// listeners. An explicit loopback or --listen specifies the entire list.
func configListen(values []string) (addrs []listenSpec, defaultLoopback bool, err error) {
	if len(values) > 0 {
		addrs, err = parseListen(values...)
		if err != nil {
			return nil, false, err
		}
		for _, a := range addrs {
			host, _, _ := net.SplitHostPort(a.addr)
			if !endpoint.PrivateIPv4(host) {
				return addrs, false, nil
			}
		}
	}
	return append([]listenSpec{{addr: proto.DefaultListen}}, addrs...), true, nil
}

// parseListen splits comma-separated listen addresses, trims them, drops
// duplicates and checks each (checkListen). At least one and at most
// maxListen addresses remain.
func parseListen(values ...string) ([]listenSpec, error) {
	var out []listenSpec
	seen := map[string]bool{}
	for _, v := range values {
		for a := range strings.SplitSeq(v, ",") {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			addr, trust := strings.CutPrefix(a, "trust@")
			if err := checkListen(addr); err != nil {
				return nil, err
			}
			if host, _, _ := net.SplitHostPort(addr); trust && !endpoint.PrivateIPv4(host) {
				return nil, fmt.Errorf("trust@ requires a private IPv4 address: %q", addr)
			}
			key := strings.ToLower(addr)
			if prev, ok := seen[key]; ok {
				if prev != trust {
					return nil, fmt.Errorf("conflicting trust@ settings for %q", addr)
				}
				continue
			}
			seen[key] = trust
			out = append(out, listenSpec{addr: addr, trust: trust})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no listen address")
	}
	if len(out) > maxListen {
		return nil, fmt.Errorf("at most %d listen addresses", maxListen)
	}
	return out, nil
}

// checkListen accepts host:port where host is "localhost", a literal
// loopback IP or a canonical dotted private IPv4 address. Other host names
// are refused: they may resolve anywhere. So are wildcards (0.0.0.0, ::),
// public addresses and non-loopback IPv6.
func checkListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 || strconv.Itoa(n) != port {
		return fmt.Errorf("invalid listen address %q: bad port", addr)
	}
	if strings.EqualFold(host, "localhost") || endpoint.PrivateIPv4(host) {
		return nil
	}
	host, _, _ = strings.Cut(host, "%")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("listen address %q: %w", addr, errListenHost)
}

// boundAllowed checks the address actually bound, after resolution.
func boundAllowed(a net.Addr) (loopback bool, err error) {
	t, ok := a.(*net.TCPAddr)
	if !ok {
		return false, errListenHost
	}
	if t.IP.IsLoopback() {
		return true, nil
	}
	if ip4 := t.IP.To4(); ip4 != nil && ip4.IsPrivate() {
		return false, nil
	}
	return false, errListenHost
}

// tcpListener is a bound listen address and its WebSocket URL.
type tcpListener struct {
	net.Listener
	url      string
	loopback bool
	trust    bool
}

func closeListeners(ls []tcpListener) {
	for _, l := range ls {
		_ = l.Close()
	}
}

// listenAll binds every address; if any fails, the ones already bound are
// closed and nothing is returned.
func listenAll(addrs []listenSpec) ([]tcpListener, error) {
	var ls []tcpListener
	fail := func(err error) ([]tcpListener, error) {
		closeListeners(ls)
		return nil, err
	}
	for _, a := range addrs {
		l, err := net.Listen("tcp", a.addr)
		if err != nil {
			return fail(err)
		}
		loopback, err := boundAllowed(l.Addr())
		if err != nil {
			_ = l.Close()
			return fail(fmt.Errorf("listen address %q: %w", a.addr, err))
		}
		ls = append(ls, tcpListener{Listener: l, url: "ws://" + l.Addr().String() + proto.WSPath, loopback: loopback, trust: a.trust})
	}
	return ls, nil
}

// primaryURL is the discovery record's URL: the first loopback listener, or
// the first listener when none is loopback.
func primaryURL(ls []tcpListener) string {
	for _, l := range ls {
		if l.loopback {
			return l.url
		}
	}
	if len(ls) == 0 {
		return ""
	}
	return ls[0].url
}
