//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func BenchmarkMultiBackendColdOpenPi(b *testing.B) {
	root := b.TempDir()
	agent := filepath.Join(root, "agent")
	state := filepath.Join(root, "state")
	dir := filepath.Join(agent, "sessions", "project")
	require.NoError(b, os.MkdirAll(dir, 0700))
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
	require.NoError(b, os.WriteFile(path, []byte(body.String()), 0600))
	// Short path under a private directory (Unix sockaddr paths are bounded).
	sockdir, err := os.MkdirTemp("", "mbsock-")
	require.NoError(b, err)
	defer os.RemoveAll(sockdir)
	socket := filepath.Join(sockdir, "sock")
	b.ReportAllocs()
	b.SetBytes(int64(body.Len()))
	b.ResetTimer()
	b.StopTimer()
	for range b.N {
		func() {
			s, err := daemon.New(daemon.Config{Token: "secret", Cwd: root, StateDir: state, BackendConfigs: daemon.FixturePiBackend(agent, "/bin/false"), NoPlanUsage: true})
			require.NoError(b, err)
			defer s.Close()
			l, err := net.Listen("unix", socket)
			require.NoError(b, err)
			h := http.Server{Handler: s.LocalHandler()}
			go h.Serve(l)
			defer h.Close()
			ctx, cancel := context.WithTimeout(b.Context(), 10*time.Second)
			defer cancel()
			c, err := client.DialLocal(ctx, "ws://localhost/ws", "secret", socket)
			require.NoError(b, err)
			defer c.Close()
			call := func(method string, v, out any) {
				if err := c.Call(ctx, method, v, out); err != nil {
					b.Fatalf("%s: %v", method, err)
				}
			}
			var ref proto.SessionOpenParams
			for {
				var rows proto.SessionsListResult
				call("sessions.list", proto.SessionsListParams{Cwd: root}, &rows)
				if len(rows.Sessions) == 1 && len(rows.Discovery) == 1 && rows.Discovery[0].Complete {
					ref.LogicalID = rows.Sessions[0].LogicalID
					break
				}
				select {
				case <-ctx.Done():
					b.Fatal("fixture not discovered")
				case <-time.After(time.Millisecond):
				}
			}
			var opened proto.SessionOpened
			var snap proto.Snapshot
			b.StartTimer()
			call("session.open", ref, &opened)
			const budget = 256 << 10
			call("session.subscribe", proto.SessionRef{Session: opened.Session.Session, MaxBytes: budget}, &snap)
			// Keep measuring all 800 items, including the history outside the initial window.
			count := len(snap.Items)
			for before := snap.ItemBase; before > 0; {
				var page proto.SessionHistoryPage
				call(proto.MethodSessionHistory, proto.SessionHistoryParams{Session: opened.Session.Session, Revision: snap.Revision, Before: before, MaxBytes: budget}, &page)
				require.That(b, page.Revision == snap.Revision && len(page.Items) > 0 && page.ItemBase+len(page.Items) == before)
				count += len(page.Items)
				before = page.ItemBase
			}
			b.StopTimer()
			require.Thatf(b, snap.Meta.Phase == proto.PhaseCold && count == 800 && len(snap.Items) > 0 && snap.Items[len(snap.Items)-1].Text == strings.Repeat("historical content <tag>\n", 512), "cold snapshot phase=%s count=%d", snap.Meta.Phase, count)
		}()
	}
}
