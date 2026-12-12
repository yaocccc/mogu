package client

import (
	"errors"
	"net"
	"syscall"
)

// Plain ws:// leaves this machine only for a private network: the host must
// be a literal, canonical dotted IPv4 address in 10/8, 172.16/12 or
// 192.168/16. No list or setting is involved. Such a connection is not
// encrypted by Mogu: whoever can read or redirect traffic on that network
// sees the PIN, the device credential and the session content. Public
// networks need wss:// or an SSH tunnel to loopback.

// peerRule constrains the resolved peer of a plain ws:// connection: none
// for wss://, loopback, or exactly the private IP:port of the address.
type peerRule struct {
	loopback bool
	exact    string // "a.b.c.d:port"
}

// AddressAllowed reports whether a daemon address may carry a PIN or a
// device credential: wss://, or ws:// to loopback or to a private IPv4
// literal, without user info, query, fragment or encoded path.
func AddressAllowed(address string) bool {
	_, _, err := checkedAddress(address)
	return err == nil
}

// PlainPrivateAddress reports an allowed ws:// address on a private IPv4
// network: allowed, but not encrypted.
func PlainPrivateAddress(address string) bool {
	_, peer, err := checkedAddress(address)
	return err == nil && peer.exact != ""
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
