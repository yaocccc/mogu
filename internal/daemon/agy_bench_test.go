//go:build linux

package daemon_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

const seedAgyBenchScript = `
import json, os, sqlite3, sys, urllib.parse

root, cwd, turns, img_every, img_bytes = sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4]), int(sys.argv[5])
conv_id = "conv-bench-images"
os.makedirs(os.path.join(root, "conversations"), exist_ok=True)
up_dir = os.path.join(root, "brain", conv_id, ".user_uploaded")
os.makedirs(up_dir, exist_ok=True)

def varint(v):
    out = bytearray()
    while True:
        b = v & 0x7f
        v >>= 7
        if v:
            out.append(b | 0x80)
        else:
            out.append(b)
            return bytes(out)

def pb_bytes(num, data):
    return varint((num << 3) | 2) + varint(len(data)) + data

def pb_str(num, s):
    return pb_bytes(num, s.encode("utf-8"))

def pb_uint(num, v):
    return varint(num << 3) + varint(v)

raw_png = b"\x89PNG\r\n\x1a\n" + bytes(i % 251 for i in range(max(img_bytes - 8, 8)))

conn = sqlite3.connect(os.path.join(root, "conversations", conv_id + ".db"))
conn.executescript("""
    CREATE TABLE trajectory_meta (trajectory_id text PRIMARY KEY, cascade_id text, trajectory_type integer, source integer);
    CREATE TABLE trajectory_metadata_blob (id text PRIMARY KEY, data blob);
    CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer, status integer, step_payload blob, error_details blob);
""")
conn.execute("INSERT INTO trajectory_meta VALUES ('t1', ?, 4, 17)", (conv_id,))
uri = "file://" + urllib.parse.quote(cwd)
conn.execute("INSERT INTO trajectory_metadata_blob VALUES ('main', ?)", (pb_bytes(1, pb_str(1, uri)),))

idx = 0
for t in range(turns):
    body = pb_str(2, f"turn {t} user prompt")
    if img_every > 0 and (t + 1) % img_every == 0:
        fpath = os.path.join(up_dir, f"img_{t:03d}.png")
        with open(fpath, "wb") as f:
            f.write(raw_png)
        media = pb_str(1, "image/png") + pb_str(5, fpath) + pb_str(25, fpath)
        body += pb_bytes(9, media)
    conn.execute("INSERT INTO steps VALUES (?, 14, 3, ?, NULL)", (idx, pb_bytes(19, body)))
    idx += 1
    ans = f"assistant reply for turn {t} " + ("detail " * 40)
    conn.execute("INSERT INTO steps VALUES (?, 15, 3, ?, NULL)", (idx, pb_bytes(20, pb_str(1, ans))))
    idx += 1
conn.commit()
conn.close()

sconn = sqlite3.connect(os.path.join(root, "conversation_summaries.db"))
sconn.executescript("""
    CREATE TABLE conversation_summaries (
        conversation_id text PRIMARY KEY, title text, preview text, step_count integer,
        last_modified_time integer, workspace_uris text, source text,
        parent_conversation_id text, not_fully_idle integer, app_data_dir text, raw_summary blob
    );
""")
sconn.execute(
    "INSERT INTO conversation_summaries VALUES (?, 'Bench Images', '', ?, 1700000000000, ?, '17', '', 0, 'antigravity-cli', NULL)",
    (conv_id, idx, json.dumps([uri])),
)
sconn.commit()
sconn.close()
`

func BenchmarkAgyColdOpenWithImages(b *testing.B) {
	base := b.TempDir()
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	state := filepath.Join(base, "state")
	cwd := filepath.Join(base, "work")
	require.NoError(b, os.MkdirAll(cwd, 0o700))

	// 40 turns, 20 images x 2 MiB = 40 MiB raw images on disk.
	cmd := exec.Command("python3", "-c", seedAgyBenchScript, root, cwd, "40", "2", fmt.Sprintf("%d", 2<<20))
	out, err := cmd.CombinedOutput()
	if err != nil {
		b.Fatalf("seed failed: %v: %s", err, out)
	}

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
