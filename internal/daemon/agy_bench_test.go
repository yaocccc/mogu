//go:build linux

package daemon_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func BenchmarkAgyColdOpenWithImages(b *testing.B) {
	base := b.TempDir()
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	state := filepath.Join(base, "state")
	cwd := filepath.Join(base, "work")
	require.NoError(b, os.MkdirAll(cwd, 0o700))

	// 40 turns, 20 images x 2 MiB = 40 MiB raw images on disk.
	seedAgyImages(b, "bench", root, cwd, 40, 2<<20)

	sockdir, err := os.MkdirTemp("", "agysock-")
	require.NoError(b, err)
	defer os.RemoveAll(sockdir)
	socket := filepath.Join(sockdir, "sock")

	fakeBin, err := filepath.Abs(filepath.Join("..", "..", "tests", "fake_agy_acp.py"))
	require.NoError(b, err)
	b.ReportAllocs()
	b.ResetTimer()
	b.StopTimer()
	for range b.N {
		func() {
			s, err := daemon.New(daemon.Config{
				Token: "secret", Cwd: cwd, StateDir: state, NoPlanUsage: true,
				BackendConfigs: []daemon.BackendConfig{{
					ID: "agy", Driver: "agy", Name: "Antigravity CLI", Enabled: true, Bin: fakeBin, Root: root,
				}},
			})
			require.NoError(b, err)
			defer s.Close()
			l, err := net.Listen("unix", socket)
			require.NoError(b, err)
			h := http.Server{Handler: s.LocalHandler()}
			go h.Serve(l)
			defer h.Close()
			ctx, cancel := context.WithTimeout(b.Context(), 15*time.Second)
			defer cancel()
			c, err := client.DialLocal(ctx, "ws://localhost/ws", "secret", socket)
			require.NoError(b, err)
			defer c.Close()

			var logicalID string
			for {
				var rows proto.SessionsListResult
				require.NoError(b, c.Call(ctx, proto.MethodSessionsList, proto.SessionsListParams{Cwd: cwd}, &rows))
				if len(rows.Sessions) == 1 && len(rows.Discovery) == 1 && rows.Discovery[0].Complete {
					logicalID = rows.Sessions[0].LogicalID
					break
				}
				time.Sleep(time.Millisecond)
			}

			var opened proto.SessionOpened
			var snap proto.Snapshot
			b.StartTimer()
			require.NoError(b, c.Call(ctx, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID}, &opened))
			require.NoError(b, c.Call(ctx, proto.MethodSessionSubscribe, proto.SessionRef{Session: opened.Session.Session, MaxBytes: 64 << 10}, &snap))
			b.StopTimer()
			require.That(b, snap.Meta.Phase == proto.PhaseCold && len(snap.Items) > 0, snap.Meta)
		}()
	}
}
