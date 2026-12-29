//go:build linux

package daemon_test

import (
	"os"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiOrphanDirectDraft(t *testing.T) {
	for _, scenario := range []string{"disconnect-first", "reject-first", "unknown"} {
		t.Run(scenario, func(t *testing.T) {
			p := piDraftScenarioFixture(t, "Idle", 0)
			file := p.writerFile()
			if scenario == "reject-first" {
				// Cleanup must wait for the failed receipt to persist.
				daemon.InstallReviewFault(p.s, "first", "failed")
			}
			reader := p.edgeFixture
			reader.w = p.observer
			p.w.send(proto.MethodSessionSubmit, localInput(p.view.Meta, p.pi, "first", "/controller-before-ack"))
			p.observer.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "draft sent" })
			requireSubmitBusy(p.w, localInput(p.view.Meta, p.pi, "second", "never send"))
			requireSubmitBusy(p.w, localInput(p.view.Meta, p.pi, "third", "neither this"))
			if scenario != "reject-first" {
				p.w.c.CloseNow()
			}
			if scenario == "unknown" {
				p.emit(`{"type":"fixture_prompt_response","success":true,"data":{"disposition":"unrecognized"}}`)
				reader.await(t, "first", "unknown")
			} else {
				p.emit(`{"type":"fixture_prompt_response","success":false,"error":"fixture rejected"}`)
				reader.await(t, "first", "failed")
			}

			// Until agent_settled the native activity still blocks idle release,
			// even if the creator is gone and a rejection reached the ledger.
			reads := len(p.journal("get_entries"))
			waitFor(t, 5*time.Second, "private draft probes", func() bool { return len(p.journal("get_entries")) >= reads+2 })
			require.That(t, len(p.journal("exit")) == 0 && p.creationReceipt().State == "creating")
			for _, id := range []string{"second", "third"} {
				reader.w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: id})
			}
			if scenario == "reject-first" {
				p.w.c.CloseNow()
			}
			p.emit(`{"type":"agent_settled"}`)
			if scenario == "unknown" {
				waitFor(t, 5*time.Second, "uncertain draft fenced after release", func() bool {
					return p.creationReceipt().State == "create_unknown"
				})
				_, err := os.Stat(file)
				require.NoError(t, err)
				require.That(t, reader.op("first").State == "unknown" && len(p.journal("exit")) == 1)
				p.requirePiInputs(t, "/controller-before-ack")
				return
			}
			idx, err := catalog.Open(p.cfg.StateDir, backend.IndexFormat())
			require.NoError(t, err)
			defer idx.Close()
			waitFor(t, 5*time.Second, "empty draft discarded after idle release", func() bool {
				op, err := idx.Operation(t.Context(), p.createOp)
				require.NoError(t, err)
				return op.State == "discarded_empty"
			})
			require.That(t, len(p.journal("start")) == 1 && len(p.journal("exit")) == 1)
			p.requirePiInputs(t, "/controller-before-ack")
		})
	}
}
