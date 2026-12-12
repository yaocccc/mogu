package main

import (
	"errors"
	"os"
	"strings"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

var (
	errRemoteTransport = errors.New("remote daemons need wss:// (a trusted HTTPS/WSS proxy), ws:// to a loopback address (an SSH tunnel), or ws:// to a private IPv4 address (10/8, 172.16/12, 192.168/16; not encrypted, trusted networks only)")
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
	if token == "" {
		token = os.Getenv(proto.EnvToken)
	}
	return remoteTarget(address, token)
}

// An empty credential here means only the saved pairing for this exact URL.
// Never consult the environment or local discovery for a restored address.
func remoteTarget(address, token string) (client.Target, error) {
	if !remoteTransportAllowed(address) {
		return client.Target{}, errRemoteTransport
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
	return client.Target{URL: address, Token: token}, nil
}

// remoteTransportAllowed accepts wss://, and ws:// only to a literal
// loopback address or "localhost" (an SSH tunnel's local end) or to a private
// IPv4 literal: the same check as the client.
func remoteTransportAllowed(address string) bool {
	return client.AddressAllowed(address)
}
