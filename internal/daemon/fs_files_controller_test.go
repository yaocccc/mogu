//go:build linux

package daemon_test

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestBoundPiFSFiles(t *testing.T) {
	for _, fence := range []string{"hidden", "unapplied", "owner"} {
		t.Run(fence, func(t *testing.T) {
			f, _ := recoveryDaemon(t, recoveryPiConfig(t))
			a, b, h, other := piRoutePair(t, f)
			// The first completed turn confirms the selected settings.
			a.snapshot(h.Session)
			a.waitPiTurn(a.turn(h, "confirm settings"))
			q := proto.FSFilesParams{Session: h.Session, Query: "wire.jsonl", Limit: 1}
			files := callResult[proto.FSFilesResult](b, proto.MethodFSFiles, q)
			require.That(t, slices.Equal(files.Files, []string{"wire.jsonl"}), files)

			switch fence {
			case "hidden":
				a.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: h.LogicalID}, nil)
				require.That(t, b.snapshot(h.Session).Meta.Hidden, "hidden history should remain readable")
			case "unapplied":
				pickPiRoute(a, h, other.RouteID, "")
			case "owner":
				reassignPiOwner(t, f, h.LogicalID)
			}
			err := b.wait(b.send(proto.MethodFSFiles, q), nil)
			require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "logical_session_required", err)
		})
	}
}
