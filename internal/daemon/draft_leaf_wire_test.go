//go:build linux

package daemon_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDraftMissingLiveLeaf(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			t.Setenv("MOGU_TEST_DRAFT_LEAF", "missing")
			p := piDraftScenarioFixture(t, "NewSend", i)
			// The last saved turn is a sibling, not a selected branch.
			rows := edgeRows(t, p.writerFile())
			n := len(rows)
			require.That(t, n >= 2 && rows[n-2]["id"] == "settings" && rows[n-1]["id"] == "user" &&
				rows[n-1]["parentId"] == nil, rows)

			m, op := p.view.Meta, p.creationReceipt()
			require.That(t, op.LogicalID == m.LogicalID && op.State == "creating" && m.ReadOnly && m.Source == "", op, m)
			err := p.observer.wait(p.observer.send(proto.MethodSessionSubmit, localInput(m, p.pi, "other", "no")), nil)
			require.That(t, err != nil && err.Reason == "identity_pending", err)
			_, prompts := p.piCalls(t)
			require.That(t, len(prompts) == 0, prompts)
		})
	}
}
