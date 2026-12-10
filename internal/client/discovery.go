package client

import (
	"errors"
	"os"

	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

// Target is where to connect. A Local target carries the private socket of
// this machine's daemon and its private credential; a remote target carries
// only the credential the caller supplied.
type Target struct {
	URL, Token string
	Local      bool
	Socket     string // private Unix socket of a Local target
}

// Discover resolves flags, environment and finally local discovery. The
// locally discovered credential is used only through the private socket: an
// explicit address never receives it, even when it equals the recorded URL.
func Discover(address, token string) (Target, error) {
	if address == "" {
		address = os.Getenv(proto.EnvURL)
	}
	if token == "" {
		token = os.Getenv(proto.EnvToken)
	}
	if address != "" {
		if token == "" {
			return Target{}, errors.New("explicit daemon URL requires a paired credential (--token, MOGU_TOKEN or a saved pairing)")
		}
		return Target{URL: address, Token: token}, nil
	}
	return DiscoverLocal()
}

// DiscoverLocal is this machine's daemon from its discovery record, ignoring
// MOGU_URL and MOGU_TOKEN: its private socket and private credential.
func DiscoverLocal() (Target, error) {
	dir, err := endpoint.StateDir()
	if err != nil {
		return Target{}, err
	}
	e, err := endpoint.Read(dir)
	if err != nil {
		return Target{}, err
	}
	if e.Socket == "" {
		return Target{}, ErrNoLocalSocket
	}
	// The record's own credential: it belongs to the daemon behind Socket.
	return Target{URL: e.URL, Token: e.Token, Local: true, Socket: e.Socket}, nil
}
