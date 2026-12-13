package client

import (
	"context"
	"errors"
	"net/http"

	"github.com/yaocccc/mogu/internal/proto"
)

// Errors returned by ProbeDaemon. None of them quotes the address, the
// token or text sent by the remote side.
var (
	// ErrDaemonAddress: the address is not a credential-free ws:// or wss:// URL.
	ErrDaemonAddress = errors.New("invalid daemon address")
	// ErrDaemonAuth: the peer refused the token (HTTP 401/403 or close 4401).
	ErrDaemonAuth = errors.New("daemon rejected the token")
	// ErrDaemonProtocol: the peer is not a compatible mogud (bad reply or
	// another protocol version).
	ErrDaemonProtocol = errors.New("daemon protocol mismatch")
	// ErrDaemonUnreachable: no WebSocket session could be established, or it
	// ended before daemon.info answered.
	ErrDaemonUnreachable = errors.New("daemon unreachable")
)

// ProbeDaemon checks once that address is a reachable mogud accepting token
// and speaking proto.Version. Like Dial it sends only a paired device
// credential (otherwise ErrNotPaired, nothing sent) to wss://, or ws:// to
// loopback or a private IPv4 address (otherwise ErrDaemonAddress). It uses exactly the given address and token:
// never discovery, environment or locally stored credentials, never
// redirects, fallbacks or retries. The connection is always closed before it
// returns. Cancelling ctx returns ctx.Err() promptly.
func ProbeDaemon(ctx context.Context, address, token string) error {
	c, status, err := dial(ctx, address, token)
	if err != nil {
		switch {
		case errors.Is(err, errDaemonURL):
			return ErrDaemonAddress
		case errors.Is(err, ErrNotPaired):
			return ErrNotPaired
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, ErrUnauthorized) || status == http.StatusForbidden:
			return ErrDaemonAuth
		}
		return ErrDaemonUnreachable
	}
	defer c.Close()
	var info proto.DaemonInfo
	if err := c.Call(ctx, proto.MethodDaemonInfo, nil, &info); err != nil {
		var pe *proto.Error
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.As(err, &pe):
			return ErrDaemonProtocol
		case c.Err() != nil:
			return ErrDaemonUnreachable
		}
		return ErrDaemonProtocol // e.g. an undecodable result
	}
	if info.Protocol != proto.Version {
		return ErrDaemonProtocol
	}
	return nil
}
