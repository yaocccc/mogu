package main

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

var (
	errRemoteTransport = errors.New("remote daemons need wss:// (a trusted HTTPS/WSS proxy), ws:// to a loopback address (an SSH tunnel), or ws:// to an origin listed in " + client.PrivateOriginsFile + " in the state directory")
	errRemoteToken     = errors.New("remote daemons accept only a paired device credential; pair this client first (on the daemon host: mogud pair open)")
)

// resolveTarget picks the daemon and the credential. Without an address it
// is this machine's daemon over its private socket. With an address the
// credential is --token, then MOGU_TOKEN, then the one saved for exactly
// that address; it must be a paired device credential, and the transport
// must be encrypted or stay on this machine.
func resolveTarget(address, token string) (client.Target, error) {
	if address == "" {
		address = os.Getenv(proto.EnvURL)
	}
	if address == "" {
		return client.Discover("", "")
	}
	if !remoteTransportAllowed(address) {
		return client.Target{}, errRemoteTransport
	}
	if token == "" {
		token = os.Getenv(proto.EnvToken)
	}
	if token == "" {
		saved, err := config.SavedDaemonToken(address)
		if err != nil {
			return client.Target{}, err
		}
		token = saved
	}
	// Remote daemons accept only credentials issued by "mogud pair"; the
	// private token never leaves this machine.
	if !strings.HasPrefix(token, proto.DeviceCredentialPrefix) || len(token) == len(proto.DeviceCredentialPrefix) {
		return client.Target{}, errRemoteToken
	}
	return client.Discover(address, token)
}

// remoteTransportAllowed accepts wss://, and ws:// only to a literal
// loopback address or "localhost" (an SSH tunnel's local end) or to an
// origin listed in client.PrivateOriginsFile (the same check as the client).
func remoteTransportAllowed(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch u.Scheme {
	case "wss":
		return true
	case "ws":
		host := u.Hostname()
		if strings.EqualFold(host, "localhost") {
			return true
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true
		}
		return client.AllowedPrivateOrigin(address)
	}
	return false
}
