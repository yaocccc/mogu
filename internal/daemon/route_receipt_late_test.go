package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDispatchPermitCommittedBeforeWriteError(t *testing.T) {
	h, op := codexDisplayAttempt(t, "permit")
	// SQLite has committed send_attempting, but the caller saw a write error.
	op.State = "queued"
	j := &routeInput{op: op}
	h.routes.sending = j
	h.dispatchWriteFailed(j, errors.New("fixture commit error"))
	row, err := h.s.index.Operation(t.Context(), op.ID)
	require.NoError(t, err)
	require.That(t, row.State == "failed" && row.Reason == "dispatch_fenced", row)
	require.That(t, h.routes.paused && !h.routes.hasWork() && !h.routes.hasDebt(), "permit was reused or left pending")
}

func TestCodexReceiptAfterWriterExit(t *testing.T) {
	for _, mode := range []string{"accepted", "in_flight", "lost_ack", "accepted_write_failure", "unknown_write_failure", "acknowledged", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			idx, err := catalog.Open("")
			require.NoError(t, err)
			defer idx.Close()
			f := drivertest.New(drivertest.Config{Kind: "codex", Models: []driver.Model{{Provider: "p", ID: "m"}}})
			cwd := t.TempDir()
			key := f.Seed("thread", cwd, "", nil)
			reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: f, Health: driver.Ready})
			require.NoError(t, err)
			l, _, err := idx.Observe(ctx, "cx", driver.Metadata{Key: key, CWD: cwd})
			require.NoError(t, err)
			l, err = idx.SelectRoute(ctx, l.ID, "route", "", 0)
			require.NoError(t, err)
			op, _, err := idx.RegisterOperation(ctx, catalog.Operation{ID: "sent", LogicalID: l.ID, Route: "route", Intent: "next", Version: l.SelectionVersion}, []byte("once"))
			require.NoError(t, err)
			s := &Server{ctx: ctx, backends: reg, index: idx, ledger: idx}
			h := &handle{s: s, jobs: make(chan func()), logicalID: l.ID, logicalOnly: true, coldMember: catalog.Member{Instance: "cx", Key: key, Availability: "available"}}
			defer func() { cancel(); h.ops.Wait() }()
			h.routes.presentation.loading = true // keep unrelated presentation reads off the mailbox
			posted := func() func() {
				t.Helper()
				select {
				case job := <-h.jobs:
					return job
				case <-time.After(3 * time.Second):
					t.Fatal("no actor result")
					return nil
				}
			}
			read := func() catalog.Operation {
				t.Helper()
				row, err := idx.Operation(ctx, op.ID)
				require.NoError(t, err)
				return row
			}
			w, err := h.routes.controller.Open(ctx, reg, "cx", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &key})
			require.NoError(t, err)
			defer w.Close()
			h.routes.writer, h.routes.epoch = w, 1
			j := &routeInput{op: op, member: h.coldMember, route: proto.ModelRoute{Provider: "p", Model: "m"}, v: proto.SubmitParams{Text: "once", Intent: "next"}}
			h.routes.sending = j
			entered := make(chan struct{}, 1)
			gate := drivertest.Gate{Entered: entered, Release: make(chan struct{})}
			switch mode {
			case "in_flight":
				f.Plan(op.ID, drivertest.Script{AfterWrite: gate})
			case "lost_ack":
				f.Plan(op.ID, drivertest.Script{AfterAccept: gate})
			}
			h.writeBound(j, w)
			var receipt func()
			if mode == "in_flight" || mode == "lost_ack" {
				select {
				case <-entered: // Neither the write nor native acceptance is a received ACK.
				case <-time.After(3 * time.Second):
					t.Fatal("no native send")
				}
			} else {
				receipt = posted() // SendAdmitted returned; delay only the actor callback.
			}
			wantAccepted := 1
			if mode == "in_flight" {
				wantAccepted = 0
			}
			require.That(t, f.Counts().AcceptedTurns == wantAccepted && read().State == "send_attempting", f.Counts())
			if mode == "unknown_write_failure" {
				InstallReviewFault(s, op.ID, "unknown")
			}
			err = h.interruptRouteOperations()
			if mode == "unknown_write_failure" {
				require.That(t, err != nil, err)
			} else {
				require.NoError(t, err)
				row := read()
				require.That(t, h.routes.sending == nil && row.State == "unknown" && row.Receipt == "", row)
			}
			// BindingExited and the closing event channel can both interrupt.
			require.NoError(t, h.interruptRouteOperations())
			require.NoError(t, w.Close())
			h.routes.writer = nil
			h.reconcilePiTail() // release ran first, with no turn ID yet
			if receipt == nil {
				receipt = posted()
			}
			if mode == "accepted_write_failure" {
				InstallReviewFault(s, op.ID, "accepted")
			}
			if mode == "acknowledged" {
				_, err = idx.AcknowledgeOperation(ctx, op.ID)
				require.NoError(t, err)
			}
			require.NoError(t, f.SetTurnEvidence(key, "turn-1", driver.TurnCompleted))
			if mode == "replacement" {
				next, err := h.routes.controller.Open(ctx, reg, "cx", driver.OpenRequest{Epoch: 2, CWD: cwd, Resume: &key})
				require.NoError(t, err)
				defer next.Close()
				other := &routeInput{op: catalog.Operation{ID: "other"}}
				h.routes.writer, h.routes.epoch, h.routes.sending = next, 2, other
				wrong := driver.Receipt{State: driver.Accepted, TurnID: "wrong"}
				h.finishBound(j, next, wrong)
				h.finishBound(&routeInput{op: other.op}, w, wrong)
				require.That(t, read().State == "unknown", read())
				receipt()
				row := read()
				require.That(t, row.Receipt == "turn-1" && row.Reason == "terminal_unknown", row)
				require.That(t, h.routes.sending == other && h.routes.writer == next && len(h.routes.turns) == 0, "replacement advanced")
				require.That(t, !h.routes.hasDebt() && !h.reconciling && f.Counts().NativeSends == 1, f.Counts())
				return
			}
			receipt()
			if mode == "accepted_write_failure" {
				require.That(t, read().State == "unknown" && h.routes.acceptedRetry != nil, read())
				h.retryAccepted()
			}
			require.That(t, !h.routes.hasDebt() && !h.routes.inFlight() && f.Counts().NativeSends == 1, f.Counts())
			if h.reconciling && (mode == "in_flight" || mode == "lost_ack" || mode == "acknowledged") {
				posted()()
			}
			row := read()
			switch mode {
			case "in_flight", "lost_ack":
				require.That(t, row.State == "unknown" && row.Receipt == "" && errors.Is(idx.CheckTail(ctx, l.ID), catalog.ErrUnresolved), row)
			case "acknowledged":
				require.That(t, row.State == "acknowledged" && row.Receipt == "", row)
			default:
				require.That(t, row.State == "accepted" && row.Reason == "terminal_unknown" && row.Receipt == "turn-1", row)
				require.That(t, errors.Is(idx.CheckTail(ctx, l.ID), catalog.ErrUnresolved), "unfenced before idle proof")
				posted()()
				row = read()
				require.That(t, row.State == "completed" && row.Receipt == "turn-1" && f.Counts().NativeSends == 1, row, f.Counts())
			}
		})
	}
}
