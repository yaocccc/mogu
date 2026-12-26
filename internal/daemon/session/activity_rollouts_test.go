package session_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardRolloutCompressed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	source := session.DashboardSource{Ledger: t.TempDir(), Reader: codexSource(root)}
	now := codexScanNow
	header := codexLine(now, "session_meta", `{"id":"one","cwd":"/work"}`)
	prompt := codexLine(now, "event_msg", `{"type":"user_message"}`)
	plain := writeSessionFixture(t, root, "2026/05/12/rollout-one", []byte(header+prompt))
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	require.NoError(t, err)
	defer enc.Close()
	// A divergent sibling must not be read when the plain file is present.
	compressed := plain + ".zst"
	frame := enc.EncodeAll([]byte(header+prompt+prompt), nil)
	require.NoError(t, os.WriteFile(compressed, frame, 0600))
	require.NoError(t, os.WriteFile(plain+".zst.tmp", frame, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(plain), "other.jsonl.zst"), frame, 0600))
	require.NoError(t, os.Symlink(compressed, filepath.Join(filepath.Dir(plain), "rollout-link.jsonl.zst")))
	check := func(turns, read int) {
		t.Helper()
		w, cache, err := (session.ActivityCache{}).RefreshSources(t.Context(), []session.DashboardSource{source}, now, nil)
		require.NoError(t, err)
		require.Thatf(t, w.Stats.TodayTurns == turns && cache.ScannedCount() == read, "turns=%d files=%d", w.Stats.TodayTurns, cache.ScannedCount())
	}
	check(1, 1)
	require.NoError(t, os.Remove(plain))
	check(2, 1)
	check(2, 0) // unchanged compressed file has a durable receipt

	// A valid prefix followed by a truncated frame must not enter the ledger.
	next := enc.EncodeAll([]byte(header+prompt+prompt+prompt), nil)
	require.NoError(t, os.WriteFile(compressed, next[:len(next)-2], 0600))
	check(2, 1)
	require.NoError(t, os.WriteFile(compressed, []byte("not zstd"), 0600))
	check(2, 1)
	require.NoError(t, os.WriteFile(compressed, next, 0600))
	check(3, 1)
	check(3, 0)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = source.Reader.Read(ctx, compressed, bytes.NewReader(frame), session.ActivityRange{Zone: now.Location(), Today: session.ActivityDay(now)})
	require.Thatf(t, errors.Is(err, context.Canceled), "unexpected cancellation error: %v", err)
}
