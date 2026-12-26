package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Isolate the cancellation/reopen boundary without a peer, actor, subprocess
// or scanner. A cancelled observer must not leave a write lock on the next
// daemon's connection to the same private index.
func TestMultiBackendIndexShutdownDuringObservation(t *testing.T) {
	t.Parallel()
	root := privateStateDir(t)
	meta := driver.Metadata{Key: driver.NativeKey{Kind: "fixture", Namespace: "private", ID: "saved"}, CWD: root}
	iterations := 8
	if os.Getenv("MOGU_STRESS") == "1" {
		iterations = 30
	}
	for range iterations {
		st, err := catalog.Open(root, backend.IndexFormat())
		require.NoError(t, err)
		row, _, err := st.Observe(t.Context(), "test", meta)
		if err != nil {
			st.Close()
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		goDone := make(chan struct{})
		entered := make(chan struct{})
		go func() {
			defer close(goDone)
			for n := 0; ctx.Err() == nil; n++ {
				if n == 1 {
					close(entered)
				}
				if _, _, e := st.Observe(ctx, "test", meta); e != nil {
					return
				}
			}
		}()
		select {
		case <-entered:
		case <-goDone:
			st.Close()
			cancel()
			t.Fatal("observer stopped before cancellation")
		}
		cancel()
		<-goDone
		require.NoError(t, st.Close())
		next, err := catalog.Open(root, backend.IndexFormat())
		require.NoError(t, err)
		err = next.Hide(t.Context(), row.ID, false)
		require.NoError(t, next.Close())
		require.Thatf(t, err == nil, "index still locked after cancelled observation, Close and reopen: %v", err)
	}
}

func TestLogicalOpenCancelledWaiter(t *testing.T) {
	t.Parallel()
	owner := make(chan struct{})
	s := &Server{opening: map[string]chan struct{}{"busy": owner}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := s.openLogical(&peer{ctx: ctx}, 1, "busy")
	require.That(t, errors.Is(err, context.Canceled) && s.opening["busy"] == owner, "cancelled open disturbed the holder", err)
}

func TestR5ReopenRetirementRefused(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	root := t.TempDir()
	idx, err := catalog.Open(filepath.Join(root, "state"), backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	key := driver.NativeKey{Kind: "codex", Namespace: root, ID: "new", Discriminator: "v"}
	row, _, err := idx.Observe(ctx, "cx", driver.Metadata{Key: key, CWD: root})
	require.NoError(t, err)
	reg, err := driver.NewRegistry()
	require.NoError(t, err)
	s := &Server{ctx: ctx, index: idx, backends: reg, opening: map[string]chan struct{}{}, byLogical: map[string]*handle{}}
	h := newHandle(s, "", root)
	h.logicalID, h.phase = row.ID, proto.PhaseFailed
	h.listed.Phase = h.phase
	h.nativeRef = catalog.NativeRef{Instance: "cx", Key: driver.NativeKey{Kind: "codex", Namespace: root, ID: "old", Discriminator: "v"}}
	h.deferReceipt("not-settled", terminalWrite{kind: persistTerminal, op: catalog.Operation{ID: "not-settled"}}) // retire must refuse
	s.byLogical[row.ID] = h
	p := &peer{ctx: ctx}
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
	err = s.openLogical(p, 1, row.ID)
	close(end)
	n := <-count
	var problem *proto.Error
	require.Thatf(t, errors.As(err, &problem) && problem.Code == proto.CodeUnavailable && problem.Reason == "binding_changed" && n == 1,
		"open returned %v after %d actor posts", err, n)
	require.That(t, !h.retired && s.byLogical[row.ID] == h && s.opening[row.ID] == nil, "lost the fenced handle or leaked the reservation")
}
