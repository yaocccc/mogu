package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestR5ReopenRetirementRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	root := t.TempDir()
	idx, err := catalog.Open(filepath.Join(root, "state"))
	require.NoError(t, err)
	defer idx.Close()
	key := driver.NativeKey{Kind: "codex", Namespace: root, ID: "new", Discriminator: "v"}
	row, _, err := idx.Observe(ctx, "cx", driver.Metadata{Key: key, CWD: root})
	require.NoError(t, err)
	reg, err := driver.NewRegistry()
	require.NoError(t, err)
	s := &Server{ctx: ctx, index: idx, backends: reg, opening: map[string]chan struct{}{}, byLogical: map[string]*handle{}}
	h := newHandle(s, "", root)
	h.logicalID, h.logicalOnly, h.phase = row.ID, true, proto.PhaseFailed
	h.listed.Phase = h.phase
	h.coldMember = catalog.Member{Instance: "cx", Key: driver.NativeKey{Kind: "codex", Namespace: root, ID: "old", Discriminator: "v"}}
	h.routes.terminalDebt = map[string]terminalWrite{"not-settled": {}} // retire must refuse
	s.byLogical[row.ID] = h
	p := &peer{ctx: ctx}
	p.logical.Store(true)
	end := make(chan struct{})
	count := make(chan int, 1)
	go func() {
		n := 0
		for {
			select {
			case job := <-h.jobs:
				n++
				job()
			case <-end:
				count <- n
				return
			}
		}
	}()
	err = s.openLogical(p, 1, row)
	close(end)
	n := <-count
	var problem *proto.Error
	if !errors.As(err, &problem) || problem.Code != proto.CodeUnavailable || problem.Reason != "binding_changed" || n != 1 {
		t.Fatalf("open returned %v after %d actor posts", err, n)
	}
	require.That(t, !h.retired && s.byLogical[row.ID] == h && s.opening[row.ID] == nil, "lost the fenced handle or leaked the reservation")
}
