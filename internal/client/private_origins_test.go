package client

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

// allowPrivate points the state directory at a fresh private directory and
// writes PrivateOriginsFile with content and mode.
func allowPrivate(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(proto.EnvStateDir, dir)
	path := filepath.Join(dir, PrivateOriginsFile)
	if content != "" {
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestPrivateOriginEntries(t *testing.T) {
	for _, s := range []string{"ws://10.0.0.5:8888", "ws://172.16.0.1:1", "ws://192.168.31.141:65535"} {
		if _, ok := privateOrigin(s); !ok {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range []string{
		"ws://10.0.0.5", "ws://10.0.0.5:0", "ws://10.0.0.5:65536", "ws://10.0.0.5:08888",
		"wss://10.0.0.5:8888", "ws://10.0.0.5:8888/", "ws://10.0.0.5:8888/ws", "ws://u@10.0.0.5:8888",
		"ws://8.8.8.8:80", "ws://172.32.0.1:80", "ws://100.64.0.1:80", "ws://127.0.0.1:80",
		"ws://010.0.0.5:80", "ws://[10.0.0.5]:80", "ws://[::ffff:10.0.0.5]:80", "ws://[fd00::1]:80", "ws://box.lan:80", "WS://10.0.0.5:80",
	} {
		if _, ok := privateOrigin(s); ok {
			t.Errorf("%q accepted", s)
		}
	}
}

// Only the listed IP:port is allowed; the port defaults to 80.
func TestCheckedAddressPrivateOrigin(t *testing.T) {
	allowPrivate(t, `["ws://10.0.0.5:8888", "ws://10.0.0.6:80"]`, 0o600)
	for addr, want := range map[string]string{
		"ws://10.0.0.5:8888/ws":  "10.0.0.5:8888",
		"ws://10.0.0.5:8888/p/w": "10.0.0.5:8888",
		"ws://10.0.0.6/ws":       "10.0.0.6:80",
	} {
		_, peer, err := checkedAddress(addr)
		if err != nil || peer.loopback || peer.exact != want {
			t.Errorf("%s: %+v %v", addr, peer, err)
		}
		if !AllowedPrivateOrigin(addr) {
			t.Errorf("%s not allowed", addr)
		}
	}
	for _, addr := range []string{
		"ws://10.0.0.5:8889/ws", "ws://10.0.0.7:8888/ws", "ws://10.0.0.5/ws",
		"ws://10.0.0.5:8888/ws?x=1", "ws://u@10.0.0.5:8888/ws", "ws://10.0.0.5:8888/ws#pin=1234567",
	} {
		if _, _, err := checkedAddress(addr); !errors.Is(err, ErrPairAddress) {
			t.Errorf("%s accepted", addr)
		}
	}
	if u, err := PairingURL("ws://10.0.0.5:8888/ws"); err != nil || u != "ws://10.0.0.5:8888/pair" {
		t.Fatalf("PairingURL: %q %v", u, err)
	}
	// wss:// and loopback are unchanged.
	if _, peer, err := checkedAddress("wss://box.example/ws"); err != nil || peer != (peerRule{}) {
		t.Fatalf("wss: %+v %v", peer, err)
	}
	if _, peer, err := checkedAddress("ws://127.0.0.1:1/ws"); err != nil || !peer.loopback {
		t.Fatalf("loopback: %+v %v", peer, err)
	}
}

// A missing, unsafe or malformed file allows nothing.
func TestPrivateOriginsFileFailsClosed(t *testing.T) {
	const addr = "ws://10.0.0.5:8888/ws"
	check := func(name string) {
		t.Helper()
		if _, _, err := checkedAddress(addr); !errors.Is(err, ErrPairAddress) {
			t.Errorf("%s: accepted", name)
		}
		if AllowedPrivateOrigin(addr) {
			t.Errorf("%s: AllowedPrivateOrigin", name)
		}
	}
	allowPrivate(t, "", 0)
	check("missing")
	allowPrivate(t, `["ws://10.0.0.5:8888"]`, 0o644)
	check("group readable")
	allowPrivate(t, `["ws://10.0.0.5:8888", "ws://8.8.8.8:80"]`, 0o600)
	check("one bad entry")
	allowPrivate(t, `{"ws://10.0.0.5:8888": true}`, 0o600)
	check("not a list")
	many := make([]string, maxPrivateOrigins+1)
	for i := range many {
		many[i] = `"ws://10.0.0.5:8888"`
	}
	allowPrivate(t, "["+strings.Join(many, ",")+"]", 0o600)
	check("too many")
	allowPrivate(t, `["ws://10.0.0.5:8888"`+strings.Repeat(" ", maxPrivateOriginsBytes)+`]`, 0o600)
	check("too large")

	// A symbolic link to a valid file is not followed.
	path := allowPrivate(t, "", 0)
	target := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(target, []byte(`["ws://10.0.0.5:8888"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	check("symlink")

	// The state directory must be private.
	path = allowPrivate(t, `["ws://10.0.0.5:8888"]`, 0o600)
	if err := os.Chmod(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	check("shared directory")
}

// The listed origin pins the resolved peer: a connection elsewhere is
// refused before any request is sent.
func TestPrivateOriginPinsPeer(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	hc := pairHTTPClient(peerRule{exact: "10.0.0.5:8888"})
	resp, err := hc.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
	}
	if err == nil || hits.Load() != 0 {
		t.Fatalf("connected elsewhere: %v hits=%d", err, hits.Load())
	}
	ok := requireExact("10.0.0.5:8888")
	if ok("tcp", "10.0.0.5:8888", nil) != nil || ok("tcp", "[::ffff:10.0.0.5]:8888", nil) != nil {
		t.Fatal("listed peer refused")
	}
	for _, peer := range []string{"10.0.0.5:8889", "10.0.0.6:8888", "127.0.0.1:8888", "[fd00::1]:8888", "bad"} {
		if ok("tcp", peer, nil) == nil {
			t.Errorf("%s accepted", peer)
		}
	}
}
