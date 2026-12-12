package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
)

// deviceCredential reads a paired credential from "Authorization: Bearer"
// or, for browsers, from the offered subprotocol "mogu.auth.<credential>".
// Query parameters and forwarded headers are never consulted.
func deviceCredential(r *http.Request) (string, bool) {
	if v := r.Header.Get("Authorization"); v != "" {
		token, ok := strings.CutPrefix(v, "Bearer ")
		return token, ok && token != ""
	}
	found := ""
	for _, h := range r.Header.Values("Sec-WebSocket-Protocol") {
		for p := range strings.SplitSeq(h, ",") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(p), proto.WSAuthSubprotocolPrefix); ok {
				if found != "" {
					return "", false // ambiguous
				}
				found = v
			}
		}
	}
	return found, found != ""
}

// servePair runs one short-lived pairing attempt on the public listener.
func (s *Server) servePair(w http.ResponseWriter, r *http.Request) {
	if !s.pairing.enter() {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	defer s.pairing.leave()
	// The invite is an explicit capability, so any origin may present it.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(pairFrameLimit)
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	write := func(reply proto.PairReply) error {
		reply.Version = proto.AuthVersion
		data, _ := json.Marshal(reply)
		wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
		defer wcancel()
		return c.Write(wctx, websocket.MessageText, data)
	}
	fail := func() {
		// No close handshake: a silent client must not hold a slot.
		_ = write(proto.PairReply{State: proto.PairFailed})
	}
	first, firstCancel := context.WithTimeout(ctx, pairFirstFrame)
	kind, data, err := c.Read(first)
	firstCancel()
	var req proto.PairRequest
	if err != nil || kind != websocket.MessageText || json.Unmarshal(data, &req) != nil || req.Invite == "" {
		fail()
		return
	}
	claim, expires, ok := s.pairing.claim(req.Invite, req.Label)
	if !ok {
		fail()
		return
	}
	// Whatever ends this attempt (timeout, disconnect, shutdown), no later
	// approval may reach it, and a credential handed over but never sent is
	// revoked at once.
	defer func() {
		if res, ok := s.pairing.abandon(claim); ok {
			_ = s.revokeDevice(res.id)
		}
	}()
	if write(proto.PairReply{State: proto.PairPending, Check: claim.check, ExpiresAt: expires.UnixMilli()}) != nil {
		return
	}
	// The client only waits; any frame or a disconnect cancels the attempt.
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_, _, _ = c.Read(ctx)
	}()
	timer := time.NewTimer(time.Until(expires))
	defer timer.Stop()
	select {
	case res, ok := <-claim.result:
		if !ok {
			fail()
			return
		}
		if write(proto.PairReply{State: proto.PairApproved, Credential: res.credential, DeviceID: res.id}) != nil {
			// Never leave a credential the client may not have received.
			_ = s.revokeDevice(res.id)
			return
		}
	case <-gone:
	case <-timer.C:
		fail()
	case <-ctx.Done():
	}
}

// revokeDevice removes a device and then closes its connections. Removal
// comes first: serveWS checks validity under mu, so a connection registered
// after this point is refused and one registered before is closed here.
func (s *Server) revokeDevice(id string) error {
	if err := s.pairing.revoke(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.peers {
		if p.device == id {
			p.cancel()
			p.c.CloseNow()
		}
	}
	return nil
}

// LocalHandler serves the private local socket: the master-token WebSocket
// and host-only pairing control. It must only be served on a Unix socket
// reachable by the daemon's user; it refuses browser requests (Origin).
func (s *Server) LocalHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		s.serveLocal(w, r)
	})
}

func (s *Server) serveLocal(w http.ResponseWriter, r *http.Request) {
	method := map[string]string{
		proto.HealthPath: "GET", proto.WSPath: "GET",
		proto.PairingOpenPath: "POST", proto.PairingStatusPath: "GET", proto.PairingApprovePath: "POST",
		proto.PairingCancelPath: "POST", proto.PairingDevicesPath: "GET", proto.PairingRevokePath: "POST",
	}[r.URL.Path]
	if method == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != method {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	switch r.URL.Path {
	case proto.HealthPath:
		writeHealth(w)
	case proto.WSPath:
		if !s.masterAuthorized(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s.serveWS(w, r, "", nil)
	case proto.PairingOpenPath:
		opened, err := s.pairing.open()
		reply(w, opened, err)
	case proto.PairingStatusPath:
		reply(w, s.pairing.status(), nil)
	case proto.PairingApprovePath:
		var req proto.PairingApprove
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			replyError(w, http.StatusBadRequest, "invalid request")
			return
		}
		device, err := s.pairing.approve(req.Check, req.WindowID)
		reply(w, device, err)
	case proto.PairingCancelPath:
		var req proto.PairingCancel // the body is optional
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			replyError(w, http.StatusBadRequest, "invalid request")
			return
		}
		reply(w, struct{}{}, s.pairing.cancel(req.WindowID))
	case proto.PairingDevicesPath:
		reply(w, proto.PairingDevices{Devices: s.pairing.list()}, nil)
	case proto.PairingRevokePath:
		var req proto.PairingRevoke
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.ID == "" {
			replyError(w, http.StatusBadRequest, "invalid request")
			return
		}
		reply(w, struct{}{}, s.revokeDevice(req.ID))
	}
}

func reply(w http.ResponseWriter, v any, err error) {
	switch {
	case errors.Is(err, errPairNoWindow), errors.Is(err, errPairBusy), errors.Is(err, errPairWindow), errors.Is(err, errPairClosed):
		replyError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errPairCheck):
		replyError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, errPairUnknown):
		replyError(w, http.StatusNotFound, err.Error())
	case err != nil:
		replyError(w, http.StatusInternalServerError, err.Error())
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
}

func replyError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
