//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestControllerColdNativeStats(t *testing.T) {
	t.Parallel()
	cfg, _ := reviewTwoPi(t)
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	row := reviewSecondRow(t, w)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
	snap := w.snapshot(opened.Session.Session)
	require.That(t, snap.Meta.Phase == proto.PhaseCold && snap.Meta.Source == "other" && snap.Meta.LogicalID == row.LogicalID, snap.Meta)
	require.That(t, len(edgeRows(t, filepath.Join(cfg.Cwd, "wire.jsonl"))) == 0, "cold stats started a writer")

	// The tool call and result share a display item. Neither the compaction
	// estimate nor the reply without usage is a current context measurement.
	want := view.Stats{UserMessages: 1, AssistantMessages: 2, ToolCalls: 1, ToolResults: 1, TotalMessages: 4}
	require.Thatf(t, snap.Meta.Stats == want, "cold native stats: %+v", snap.Meta.Stats)
}
