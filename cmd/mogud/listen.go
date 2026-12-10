package main

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
)

// maxListen caps the number of TCP listen addresses.
const maxListen = 8

var errListenHost = errors.New("mogud listens only on loopback (127.0.0.1, ::1, localhost) or on literal private IPv4 addresses " +
	"(10/8, 172.16/12, 192.168/16); for anything else put a trusted HTTPS/WSS reverse proxy or an SSH tunnel in front of it")

// plainPrivateNote is printed when a listener is on a private network
// address rather than loopback.
const plainPrivateNote = "Note: plain WebSocket (ws://) on a private network address. Mogu does not encrypt it: " +
	"use it only on a trusted private network. TCP still accepts only paired device credentials."

// parseListen splits comma-separated listen addresses, trims them, drops
// duplicates and checks each (checkListen). At least one and at most
// maxListen addresses remain.
func parseListen(values ...string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, v := range values {
		for _, a := range strings.Split(v, ",") {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			if err := checkListen(a); err != nil {
				return nil, err
			}
			if key := strings.ToLower(a); !seen[key] {
				seen[key] = true
				out = append(out, a)
			}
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
	if strings.EqualFold(host, "localhost") || privateIPv4(host) {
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
}

// listenAll binds every address; if any fails, the ones already bound are
// closed and nothing is returned.
func listenAll(addrs []string) ([]tcpListener, error) {
	var ls []tcpListener
	fail := func(err error) ([]tcpListener, error) {
		for _, l := range ls {
			_ = l.Close()
		}
		return nil, err
	}
	for _, a := range addrs {
		l, err := net.Listen("tcp", a)
		if err != nil {
			return fail(err)
		}
		loopback, err := boundAllowed(l.Addr())
		if err != nil {
			_ = l.Close()
			return fail(fmt.Errorf("listen address %q: %w", a, err))
		}
		ls = append(ls, tcpListener{Listener: l, url: "ws://" + l.Addr().String() + proto.WSPath, loopback: loopback})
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

// privateIPv4 reports a canonical dotted IPv4 literal in 10/8, 172.16/12 or
// 192.168/16.
func privateIPv4(h string) bool {
	ip := net.ParseIP(h)
	if ip == nil || ip.To4() == nil || ip.To4().String() != h {
		return false
	}
	return ip.IsPrivate()
}
