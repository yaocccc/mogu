//go:build unix

package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/require"
)

type observedPiProof struct {
	*pi.Driver
	acquired chan struct{}
}

func (d observedPiProof) AcquireIdle(ctx context.Context, k driver.NativeKey) (driver.IdleProof, error) {
	proof, err := d.Driver.AcquireIdle(ctx, k)
	if err == nil {
		select {
		case d.acquired <- struct{}{}:
		default:
		}
	}
	return proof, err
}

func TestPiEvidenceReleasedOnDiscard(t *testing.T) {
	for _, test := range []string{"retired", "post_failed", "epoch"} {
		t.Run(test, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			agent := filepath.Join(root, "agent")
			file := filepath.Join(agent, "sessions", "project", "seed.jsonl")
			must := func(err error) {
				t.Helper()
				require.NoError(t, err)
			}
			must(os.MkdirAll(filepath.Dir(file), 0700))
			must(os.WriteFile(file, []byte(fmt.Sprintf(`{"type":"session","version":3,"id":"pi","cwd":%q}
{"type":"message","id":"one","parentId":null,"message":{"role":"user","content":"one"}}`+"\n", root)), 0600))
			d, err := pi.New(pi.Config{AgentDir: agent, Bin: "unused"})
			must(err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p, err := d.Discover(ctx, "")
			must(err)
			require.That(t, len(p.Entries) == 1, p)
			idx, err := catalog.Open("")
			must(err)
			defer idx.Close()
			l, _, err := idx.Observe(ctx, "other", p.Entries[0])
			must(err)
			l, err = idx.SelectRoute(ctx, l.ID, "route", "", 0)
			must(err)
			_, _, err = idx.RegisterOperation(ctx, catalog.Operation{ID: "op", LogicalID: l.ID, Route: "route", Intent: "next", Version: l.SelectionVersion}, []byte("once"))
			must(err)
			_, err = idx.AdvanceOperation(ctx, "op", "registered", "send_attempting", "", "")
			must(err)
			_, err = idx.AdvanceOperation(ctx, "op", "send_attempting", "accepted", "ack", "")
			must(err)
			must(idx.RecoverOperations(ctx))
			observed := observedPiProof{d, make(chan struct{}, 1)}
			reg, err := driver.NewRegistry(driver.Instance{ID: "other", Kind: "pi", Driver: observed, Health: driver.Ready})
			must(err)
			h := &handle{s: &Server{ctx: ctx, index: idx, backends: reg}, logicalID: l.ID, logicalOnly: true, jobs: make(chan func()), done: make(chan struct{})}
			defer func() { cancel(); h.ops.Wait() }()
			h.reconcilePiTail()
			if test == "post_failed" {
				select {
				case <-observed.acquired:
				case <-time.After(3 * time.Second):
					t.Fatal("no proof")
				}
				if status, err := rpc.ProbeSession(agent, file); err != nil || status.Busy {
					t.Fatal("local proof is not an external writer", status, err)
				}
				close(h.done)
			} else {
				select {
				case cb := <-h.jobs:
					if test == "retired" {
						h.retired = true
					} else {
						h.routes.epoch++
						h.routes.transition.Store(true)
					}
					if w, e := rpc.AcquireSession(agent, file); e == nil {
						w.Close()
						t.Fatal("unprotected callback")
					}
					cb()
				case <-time.After(3 * time.Second):
					t.Fatal("missing callback")
				}
			}
			h.ops.Wait()
			op, err := idx.Operation(t.Context(), "op")
			must(err)
			require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
			w, err := rpc.AcquireSession(agent, file)
			must(err)
			must(w.Close())
		})
	}
}
