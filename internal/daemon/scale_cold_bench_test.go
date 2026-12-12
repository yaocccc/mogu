//go:build linux

package daemon_test

// Deliberately uses only baseline types so this exact benchmark can also be
// copied into an isolated checkout of the pre-index daemon for comparison.
import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

func BenchmarkMultiBackendColdOpenPi(b *testing.B) {
	root := b.TempDir()
	agent := filepath.Join(root, "agent")
	state := filepath.Join(root, "state")
	dir := filepath.Join(agent, "sessions", "project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		b.Fatal(err)
	}
	path := filepath.Join(dir, "scale.jsonl")
	var body strings.Builder
	fmt.Fprintf(&body, "{\"type\":\"session\",\"id\":\"scale\",\"cwd\":%q}\n", root)
	content, _ := json.Marshal(map[string]any{"role": "user", "content": strings.Repeat("historical content <tag>\n", 512)})
	for i := range 800 {
		parent := "null"
		if i > 0 {
			parent = fmt.Sprintf("\"m%d\"", i-1)
		}
		fmt.Fprintf(&body, "{\"type\":\"message\",\"id\":\"m%d\",\"parentId\":%s,\"message\":%s}\n", i, parent, content)
	}
	if err := os.WriteFile(path, []byte(body.String()), 0600); err != nil {
		b.Fatal(err)
	}
	// Short path under a private directory (Unix sockaddr paths are bounded).
	sockdir, err := os.MkdirTemp("", "mbsock-")
	if err != nil {
		b.Fatal(err)
	}
	defer os.RemoveAll(sockdir)
	socket := filepath.Join(sockdir, "sock")
	b.ReportAllocs()
	b.SetBytes(int64(body.Len()))
	b.ResetTimer()
	b.StopTimer()
	for range b.N {
		func() {
			s, err := daemon.New(daemon.Config{Token: "secret", Cwd: root, StateDir: state, AgentDir: agent, Pi: "/bin/false", NoPlanUsage: true})
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			l, err := net.Listen("unix", socket)
			if err != nil {
				b.Fatal(err)
			}
			h := http.Server{Handler: s.LocalHandler()}
			go h.Serve(l)
			defer h.Close()
			ctx, cancel := context.WithTimeout(b.Context(), 10*time.Second)
			defer cancel()
			c, err := client.DialLocal(ctx, "ws://localhost/ws", "secret", socket)
			if err != nil {
				b.Fatal(err)
			}
			defer c.Close()
			call := func(method string, v, out any) {
				if err := c.Call(ctx, method, v, out); err != nil {
					b.Fatalf("%s: %v", method, err)
				}
			}
			var info struct{ Features []string }
			call("daemon.info", nil, &info)
			ref := map[string]string{"file": path}
			if slices.Contains(info.Features, "logicalSessionsV1") {
				call("client.enableFeatures", map[string]any{"features": []string{"logicalSessionsV1"}}, nil)
				for {
					var rows struct {
						Sessions  []struct{ LogicalID string }
						Discovery []struct{ Complete bool }
					}
					call("sessions.list", map[string]string{"cwd": root}, &rows)
					if len(rows.Sessions) == 1 && len(rows.Discovery) == 1 && rows.Discovery[0].Complete {
						ref = map[string]string{"logicalId": rows.Sessions[0].LogicalID}
						break
					}
					select {
					case <-ctx.Done():
						b.Fatal("fixture not discovered")
					case <-time.After(time.Millisecond):
					}
				}
			}
			var opened proto.SessionOpened
			var snap proto.Snapshot
			b.StartTimer()
			call("session.open", ref, &opened)
			call("session.subscribe", proto.SessionRef{Session: opened.Session.Session}, &snap)
			b.StopTimer()
			if snap.Meta.Phase != proto.PhaseCold || len(snap.Items) != 800 || snap.Items[799].Text != strings.Repeat("historical content <tag>\n", 512) {
				b.Fatalf("cold snapshot phase=%s count=%d", snap.Meta.Phase, len(snap.Items))
			}
		}()
	}
}
