//go:build linux

package daemon_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDeleteRequiresConfirmedIdle(t *testing.T) {
	t.Parallel()
	for i, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			m := p.turn("warm", "warm").Meta
			path := p.writerFile()
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			pid, _ := p.piCalls(t)
			require.That(t, pid > 0 && alive(pid), pid)
			// Use the client's address, not the writer's private path.
			del := proto.SessionsDeleteParams{File: m.File}
			if m.File == "" {
				require.That(t, m.NativeDelete && m.LogicalID != "", m)
				del.LogicalID = m.LogicalID
			}
			require.That(t, (del.File != "") == (i == 0), del)
			require.NoError(t, os.WriteFile(filepath.Join(p.root, "hold-controller-idle"), nil, 0600))
			for _, force := range []bool{false, true} {
				del.Force = force
				refusal := p.call(proto.MethodSessionsDelete, del, nil)
				require.That(t, refusal != nil && refusal.Code == proto.CodeBusy, del, refusal)
				after, err := os.ReadFile(path)
				require.NoError(t, err)
				require.That(t, bytes.Equal(before, after) && alive(pid), "changed history or stopped writer", del)
				current, inputs := p.piCalls(t)
				require.That(t, current == pid && slices.Equal(inputs, []string{"warm"}), current, inputs)
			}
		})
	}
}
