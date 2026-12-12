package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// probeServer answers daemon.info with info (or reply when set) for the
// bearer token "mogu_dev_probeTestCredential00001"; it records every Authorization header and
// whether the connection was closed by the client.
type probeServer struct {
	url    string
	auths  chan string
	closed chan struct{}
	conns  atomic.Int32
}

func newProbeServer(t *testing.T, status int, reply func(ctx context.Context, c *websocket.Conn, f proto.Frame)) *probeServer {
	t.Helper()
	s := &probeServer{auths: make(chan string, 8), closed: make(chan struct{}, 8)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.auths <- r.Header.Get("Authorization")
		if status != 0 {
			http.Error(w, "SERVER-SECRET-DETAIL", status)
			return
		}
		if r.Header.Get("Authorization") != "Bearer mogu_dev_probeTestCredential00001" {
			http.Error(w, "nope", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		s.conns.Add(1)
		defer ws.CloseNow()
		for {
			var f proto.Frame
			if err := wsjson.Read(r.Context(), ws, &f); err != nil {
				s.closed <- struct{}{}
				return
			}
			reply(r.Context(), ws, f)
		}
	}))
	t.Cleanup(srv.Close)
	s.url = "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath
	return s
}

func infoReply(protocol int) func(context.Context, *websocket.Conn, proto.Frame) {
	return func(ctx context.Context, c *websocket.Conn, f proto.Frame) {
		raw := []byte(`{"version":"x","protocol":` + itoa(protocol) + `}`)
		wsjson.Write(ctx, c, proto.Frame{ID: f.ID, Result: raw})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func waitClosed(t *testing.T, s *probeServer) {
	t.Helper()
	select {
	case <-s.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("probe left the connection open")
	}
}

func TestProbeDaemonSuccessClosesAndSendsOnlyGivenToken(t *testing.T) {
	t.Setenv(proto.EnvToken, "env-token")
	t.Setenv(proto.EnvURL, "ws://127.0.0.1:1/ws")
	s := newProbeServer(t, 0, infoReply(proto.Version))
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	require.NoError(t, ProbeDaemon(ctx, s.url, "mogu_dev_probeTestCredential00001"))
	if got := <-s.auths; got != "Bearer mogu_dev_probeTestCredential00001" {
		t.Fatalf("authorization %q", got)
	}
	waitClosed(t, s)
	require.That(t, s.conns.Load() == 1 && len(s.auths) == 0, "probe retried or reconnected")
}

func TestProbeDaemonAuthRejected(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		s := newProbeServer(t, status, nil)
		err := ProbeDaemon(t.Context(), s.url, "mogu_dev_wrongSECRETcredential01")
		require.Thatf(t, errors.Is(err, ErrDaemonAuth), "%d: %v", status, err)
		if msg := err.Error(); strings.Contains(msg, "SECRET") || strings.Contains(msg, "127.0.0.1") {
			t.Fatalf("error leaks input or server text: %q", msg)
		}
		if len(s.auths) != 1 {
			t.Fatalf("%d: %d attempts", status, len(s.auths))
		}
	}
	// Other refusals are not reported as an auth failure.
	s := newProbeServer(t, http.StatusInternalServerError, nil)
	if err := ProbeDaemon(t.Context(), s.url, "mogu_dev_probeTestCredential00001"); !errors.Is(err, ErrDaemonUnreachable) {
		t.Fatal(err)
	}
}

func TestProbeDaemonProtocolMismatch(t *testing.T) {
	for name, reply := range map[string]func(context.Context, *websocket.Conn, proto.Frame){
		"version": infoReply(proto.Version + 1),
		"garbage": func(ctx context.Context, c *websocket.Conn, f proto.Frame) {
			wsjson.Write(ctx, c, proto.Frame{ID: f.ID, Result: []byte(`"SECRET"`)})
		},
		"error": func(ctx context.Context, c *websocket.Conn, f proto.Frame) {
			wsjson.Write(ctx, c, proto.Frame{ID: f.ID, Error: &proto.Error{Code: proto.CodeUnknownMethod, Message: "SECRET"}})
		},
	} {
		s := newProbeServer(t, 0, reply)
		err := ProbeDaemon(t.Context(), s.url, "mogu_dev_probeTestCredential00001")
		require.Thatf(t, errors.Is(err, ErrDaemonProtocol) && !strings.Contains(err.Error(), "SECRET"), "%s: %v", name, err)
		waitClosed(t, s)
	}
}

func TestProbeDaemonRejectsBadAddressWithoutDialing(t *testing.T) {
	for _, a := range []string{"http://h/ws", "ws://u:SECRET@h/ws", "ws://h/ws?token=SECRET", "ws://h/ws#SECRET", "SECRET"} {
		err := ProbeDaemon(t.Context(), a, "mogu_dev_probeTestCredential00001")
		require.Thatf(t, errors.Is(err, ErrDaemonAddress) && !strings.Contains(err.Error(), "SECRET"), "%q: %v", a, err)
	}
	// Nothing listening.
	if err := ProbeDaemon(t.Context(), "ws://127.0.0.1:1/ws", "mogu_dev_probeTestCredential00001"); !errors.Is(err, ErrDaemonUnreachable) {
		t.Fatal(err)
	}
}

func TestProbeDaemonCancelStopsWaiting(t *testing.T) {
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	s := newProbeServer(t, 0, func(ctx context.Context, c *websocket.Conn, f proto.Frame) {
		select { // never answer
		case <-hold:
		case <-ctx.Done():
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ProbeDaemon(ctx, s.url, "mogu_dev_probeTestCredential00001") }()
	<-s.auths
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.That(t, errors.Is(err, context.Canceled), err)
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not return promptly")
	}
}
