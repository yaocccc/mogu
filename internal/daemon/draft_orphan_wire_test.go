//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiOrphanPausedDraft(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"disconnect-first", "reject-first", "unknown"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			p := piScenarioFixture(t, "Idle", 0)
			if scenario == "reject-first" {
				// A failed cancellation must leave the input for a later probe.
				daemon.InstallReviewFault(p.s, "second", "cancelled")
			}
			reader := p.edgeFixture
			reader.w = p.observer
			p.w.send(proto.MethodSessionSubmit, localInput(p.view.Meta, p.pi, "first", "/controller-before-ack"))
			p.observer.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "draft sent" })
			p.edgeFixture.submit(p.h, p.pi, "second", "never send", "queued")
			p.edgeFixture.submit(p.h, p.pi, "third", "neither this", "queued")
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
			if scenario != "disconnect-first" {
				p.emit(`{"type":"agent_settled"}`)
			}

			// Observe a full probe cycle while at least one guard still holds:
			// native activity, a connected (never subscribed) creator or uncertainty.
			reads := len(p.journal("get_entries"))
			waitFor(t, 5*time.Second, "private draft probes", func() bool { return len(p.journal("get_entries")) >= reads+2 })
			for _, id := range []string{"second", "third"} {
				op := reader.op(id)
				require.That(t, op.State == "queued", op)
			}
			switch scenario {
			case "unknown":
				require.That(t, reader.op("first").State == "unknown" && len(p.journal("exit")) == 0)
				p.requirePiInputs(t, "/controller-before-ack")
				return
			case "disconnect-first":
				p.emit(`{"type":"agent_settled"}`)
			case "reject-first":
				p.w.c.CloseNow()
			}

			reader.await(t, "second", "cancelled")
			reader.await(t, "third", "cancelled")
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
