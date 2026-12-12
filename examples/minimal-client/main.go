// Command minimal-client is a complete Mogu client in one file. It speaks the
// protocol directly (see docs/protocol.md) and imports nothing from this
// module, only the standard library and a WebSocket library: any language
// with WebSocket and JSON support can do the same.
//
// It authenticates with a paired device credential (mogu_dev_…, issued by
// "mogud --pair"); the daemon's private token is never accepted over TCP.
// Plain ws:// is allowed only to a loopback address (an SSH tunnel); use
// wss:// through a trusted TLS proxy otherwise. Redirects and proxy
// settings are ignored so the credential is never sent to another address.
//
//	MOGU_URL=wss://mogu.example.com/ws MOGU_TOKEN=mogu_dev_... go run ./examples/minimal-client
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// frame is the protocol's single envelope for requests, responses and events.
type frame struct {
	ID     uint64          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Event string `json:"event,omitempty"`
}

type conn struct {
	ws   *websocket.Conn
	next uint64
}

// call sends one request and waits for its response, skipping events
// (a real client would dispatch them; unknown events must be ignored).
func (c *conn) call(ctx context.Context, method string, params, result any) error {
	c.next++
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := json.Marshal(frame{ID: c.next, Method: method, Params: p})
	if err != nil {
		return err
	}
	if err := c.ws.Write(ctx, websocket.MessageText, req); err != nil {
		return err
	}
	for {
		_, data, err := c.ws.Read(ctx)
		if err != nil {
			return err
		}
		var f frame
		if err := json.Unmarshal(data, &f); err != nil {
			return err
		}
		if f.Event != "" || f.ID != c.next {
			continue
		}
		if f.Error != nil {
			return fmt.Errorf("%s: %s (%s)", method, f.Error.Message, f.Error.Code)
		}
		return json.Unmarshal(f.Result, result)
	}
}

// checkTransport accepts wss://, or ws:// to a literal loopback address or
// localhost, without credentials, query or fragment in the URL. It reports
// whether the connection must stay on loopback (plain ws://).
func checkTransport(address string) (loopback bool, err error) {
	u, err := url.Parse(address)
	if err == nil && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		switch u.Scheme {
		case "wss":
			return false, nil
		case "ws":
			host := u.Hostname()
			if strings.EqualFold(host, "localhost") {
				return true, nil
			}
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
				return true, nil
			}
		}
	}
	return false, errors.New("MOGU_URL must be wss://…, or ws:// to a loopback address (SSH tunnel), without query or fragment")
}

// httpClient never uses a proxy (which would carry a loopback or tunnel
// connection elsewhere) or follows a redirect. For plain ws:// the resolved
// peer must be loopback, so "localhost" cannot resolve to another host.
func httpClient(loopback bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if loopback {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
				return errors.New("ws:// must connect to a loopback address")
			}
			return nil
		}
	}
	return &http.Client{
		Transport: &http.Transport{Proxy: nil, DialContext: d.DialContext, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirect refused")
		},
	}
}

func run() error {
	address, token := os.Getenv("MOGU_URL"), os.Getenv("MOGU_TOKEN")
	if address == "" || token == "" {
		return errors.New("set MOGU_URL (e.g. wss://mogu.example.com/ws) and MOGU_TOKEN (a paired device credential)")
	}
	loopback, err := checkTransport(address)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(token, "mogu_dev_") {
		return errors.New("MOGU_TOKEN must be a paired device credential (mogu_dev_…); pair with mogud --pair")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, address, &websocket.DialOptions{
		HTTPClient: httpClient(loopback),
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(128 << 20) // snapshots and events can be large
	c := &conn{ws: ws}

	var info struct {
		Version  string   `json:"version"`
		Protocol int      `json:"protocol"`
		Hostname string   `json:"hostname"`
		Features []string `json:"features"`
	}
	if err := c.call(ctx, "daemon.info", struct{}{}, &info); err != nil {
		return err
	}
	if info.Protocol != 1 {
		return fmt.Errorf("unsupported protocol %d", info.Protocol)
	}
	fmt.Printf("mogud %s on %s (protocol %d)\n", info.Version, info.Hostname, info.Protocol)

	if err := inspectOperation(ctx, c, info.Features, os.Getenv("MOGU_OPERATION_ID")); err != nil {
		return err
	}

	var live struct {
		Sessions []struct {
			Session string `json:"session"`
			Title   string `json:"title"`
			Status  string `json:"status"`
			Cwd     string `json:"cwd"`
		} `json:"sessions"`
	}
	if err := c.call(ctx, "sessions.live", struct{}{}, &live); err != nil {
		return err
	}
	fmt.Printf("%d running session(s)\n", len(live.Sessions))
	for _, s := range live.Sessions {
		fmt.Printf("  %s  %-8s %s  (%s)\n", s.Session, s.Status, s.Title, s.Cwd)
	}
	return ws.Close(websocket.StatusNormalClosure, "")
}

// The optional lookup is read-only even after a timeout, disconnection or
// not_found. Never infer non-delivery or generate a replacement operation ID.
func inspectOperation(ctx context.Context, c *conn, offered []string, id string) error {
	type features struct {
		Features []string `json:"features"`
	}
	want := features{}
	for _, name := range []string{"logicalSessionsV1", "modelRoutesV1"} {
		if !slices.Contains(offered, name) {
			break // model routes depend on logical sessions
		}
		want.Features = append(want.Features, name)
	}
	var enabled features
	if len(want.Features) > 0 {
		if err := c.call(ctx, "client.enableFeatures", want, &enabled); err != nil {
			return err
		}
	}
	if id == "" {
		return nil
	}
	if len(want.Features) != 2 || !slices.Contains(enabled.Features, "modelRoutesV1") || !slices.Contains(enabled.Features, "logicalSessionsV1") {
		return errors.New("operation lookup not negotiated on this connection")
	}
	var op struct {
		ID    string `json:"operationId"`
		State string `json:"state"`
	}
	if err := c.call(ctx, "operations.get", map[string]string{"operationId": id}, &op); err != nil {
		return err
	}
	if op.ID != id || op.State == "" {
		return errors.New("invalid operation response")
	}
	fmt.Printf("Operation %q: %q (no send attempted)\n", op.ID, op.State)
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "minimal-client:", err)
		os.Exit(1)
	}
}
