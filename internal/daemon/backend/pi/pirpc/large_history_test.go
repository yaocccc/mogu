package pirpc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/require"
)

// Run explicitly with -run '^$' -bench '^BenchmarkLargePiHistory$' -benchtime=1x.
// Stream the same two records over RPC, padding the second response past the limit.
func BenchmarkLargePiHistory(b *testing.B) {
	const fake = `
import json, sys
path = sys.argv[1]
n = 0
for line in sys.stdin:
    req = json.loads(line)
    cmd = req['type']
    reply = dict(type='response', id=req['id'], command=cmd, success=True)
    if cmd == 'get_entries':
        n += 1
        print(json.dumps(reply)[:-1] + ',"data":{"leafId":"a","entries":[', end='')
        with open(path) as f:
            next(f)
            for chunk in iter(lambda: f.read(1 << 20), ''):
                sys.stdout.write(chunk.replace('\n', ','))
        if n % 2 == 0:
            sys.stdout.write(' ' * (17 << 20))
        print(']}}', flush=True)
    else:
        reply['data'] = dict(sessionId='large', sessionFile=path) if cmd == 'get_state' else dict(totalMessages=n)
        print(json.dumps(reply), flush=True)
`
	dir := b.TempDir()
	script := filepath.Join(dir, "fake.py")
	require.NoError(b, os.WriteFile(script, []byte(fake), 0600))
	file := filepath.Join(dir, "large.jsonl")
	const prefix = `{"type":"session","version":3,"id":"large","cwd":"/tmp"}
{"type":"message","id":"u","parentId":null,"message":{"role":"user","timestamp":1000,"content":"`
	const suffix = `"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","timestamp":2000,"stopReason":"stop","content":[{"type":"text","text":"tail"}]}}`
	f, err := os.Create(file)
	require.NoError(b, err)
	write := func(s string) { _, err := f.WriteString(s); require.NoError(b, err) }
	write(prefix)
	block := strings.Repeat("example ", 1<<17)
	for left := 256<<20 - len(prefix) - len(suffix); left > 0; left -= len(block) {
		write(block[:min(len(block), left)])
	}
	write(suffix)
	require.NoError(b, f.Close())
	check := func(s *session.State) {
		require.Thatf(b, len(s.Items) == 2 && len(s.Items[0].Text) > 64<<20 && s.Items[1].Text == "tail", "incomplete history: %d items", len(s.Items))
	}
	b.ResetTimer()
	for b.Loop() {
		start := time.Now()
		var cold session.State
		_, p, err := cold.SnapshotPreparation().PrepareFile(file)
		require.NoError(b, err)
		cold.ApplySnapshot(p)
		check(&cold)
		b.Log("cold", time.Since(start))
		start = time.Now()
		in, err := os.Open(file)
		require.NoError(b, err)
		role, stop, end, user, err := session.TimedBranchEvidence(in)
		require.NoError(b, in.Close())
		require.NoError(b, err)
		require.Thatf(b, role == "assistant" && stop == "stop" && end == 2000 && user == 1000, "bad evidence: %q %q %d %d", role, stop, end, user)
		b.Log("evidence", time.Since(start))
		c, err := rpc.Start(rpc.Config{Bin: "python3", Cwd: dir, AgentDir: dir, NoSession: true, Args: []string{script, file}})
		require.NoError(b, err)
		b.Cleanup(func() { _ = c.Close() })
		var live session.State
		for i := 1; i <= 2; i++ {
			start = time.Now()
			ctx, cancel := context.WithTimeout(b.Context(), 20*time.Second)
			p, err := QuerySnapshot(ctx, c, file, "large", live.SnapshotPreparation(), false)
			cancel()
			require.NoError(b, err)
			live.ApplySnapshot(p)
			check(&live)
			if p.HasEntries() != (i == 1) || live.Stats.TotalMessages != i {
				b.Fatalf("RPC %d: history=%v stats=%d", i, p.HasEntries(), live.Stats.TotalMessages)
			}
			b.Logf("RPC %d: %s", i, time.Since(start))
		}
		require.NoError(b, c.Close())
	}
}
