package daemon

import (
	"context"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Isolate the cancellation/reopen boundary without a peer, actor, subprocess
// or scanner. A cancelled observer must not leave a write lock on the next
// daemon's connection to the same private index.
func TestMultiBackendIndexShutdownDuringObservation(t *testing.T) {
	root := privateStateDir(t)
	meta := driver.Metadata{Key: driver.NativeKey{Kind: "fixture", Namespace: "private", ID: "saved"}, CWD: root}
	for range 30 {
		st, err := catalog.Open(root)
		if err != nil {
			t.Fatal(err)
		}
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
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		next, err := catalog.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		err = next.Hide(t.Context(), row.ID, false)
		if e := next.Close(); e != nil {
			t.Fatal(e)
		}
		if err != nil {
			t.Fatalf("index still locked after cancelled observation, Close and reopen: %v", err)
		}
	}
}
