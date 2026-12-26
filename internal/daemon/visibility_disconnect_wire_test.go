//go:build linux

package daemon_test

import (
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiVisibilityAfterDisconnect(t *testing.T) {
	t.Parallel()
	for i, path := range []string{"first", "secondary"} {
		for _, method := range []string{proto.MethodSessionsHide, proto.MethodSessionsRestore} {
			t.Run(path+"/"+method, func(t *testing.T) {
				p := piScenarioFixture(t, "NewSend", i)
				m := p.turn("warm", "warm").Meta
				hide := method == proto.MethodSessionsHide
				if !hide {
					m = p.setHidden(m, true)
				}
				require.That(t, m.Hidden != hide && m.Actions.Fork == hide, m)
				peers := []*wire{p.w, p.observer}
				for _, w := range peers {
					w.events = nil
				}
				writer := p.connect(t)
				writer.send(method, proto.LogicalRef{LogicalID: m.LogicalID})
				// Observe the commit independently, without waiting for the
				// initiating peer's RPC result or re-opening the handle.
				waitFor(t, 3*time.Second, "durable visibility", func() bool {
					rows := callResult[proto.SessionsListResult](p.w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: hide})
					return slices.ContainsFunc(rows.Sessions, func(row proto.SessionSummary) bool {
						return row.LogicalID == m.LogicalID
					})
				})
				writer.c.CloseNow()
				for _, w := range peers {
					waitFor(t, 2*time.Second, "subscriber visibility and actions", func() bool {
						live := liveList(w)
						patches := decodedWireEvents[proto.Patch](t, w.events, proto.EventSessionPatch)
						return len(live) == 1 && live[0].Session == p.h && live[0].Hidden == hide &&
							slices.ContainsFunc(patches, func(v proto.Patch) bool {
								return v.Session == p.h && v.Meta != nil && v.Meta.Hidden == hide && v.Meta.Actions.Fork != hide
							})
					})
				}
				next := p.connect(t)
				o := callResult[proto.SessionOpened](next, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
				require.That(t, o.Session.Session == p.h && o.Session.Hidden == hide, o)
				current := next.snapshot(p.h).Meta
				require.That(t, current.Hidden == hide && current.Actions.Fork != hide, current)
			})
		}
	}
}
