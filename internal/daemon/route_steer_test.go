package daemon

import (
	"context"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestControllerPiSteerModelCheck(t *testing.T) {
	for _, mode := range []string{"active", "settling", "ended", "replaced"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			idx, err := catalog.Open("", backend.IndexFormat())
			require.NoError(t, err)
			defer idx.Close()
			model := driver.Model{Provider: "p", ID: "m"}
			f := &executionFake{
				Fake:   drivertest.New(drivertest.Config{Kind: "pi", Models: []driver.Model{model}}),
				policy: driver.ExecutionPolicy{UnkeyedTurns: true},
			}
			cwd := t.TempDir()
			key := f.Seed("thread", cwd, "", nil)
			inst := driver.Instance{ID: "local", Kind: "pi", Driver: f, Health: driver.Ready, Capabilities: driver.Capabilities{Steer: true}}
			reg, err := driver.NewRegistry(inst)
			require.NoError(t, err)
			rows, err := instanceRoutes(inst, []driver.RouteModel{{Model: model}})
			require.NoError(t, err)
			route := rows[0]
			l, _, err := idx.Observe(ctx, inst.ID, driver.Metadata{Key: key, CWD: cwd})
			require.NoError(t, err)
			l, err = idx.SelectRoute(ctx, l.ID, route.RouteID, "", 0)
			require.NoError(t, err)
			op, _, err := idx.RegisterOperation(ctx, catalog.Operation{ID: "steer", LogicalID: l.ID, Route: route.RouteID, Intent: "steer", Version: l.SelectionVersion}, []byte("once"))
			require.NoError(t, err)
			s := &Server{ctx: ctx, backends: reg, index: idx, ledger: idx}
			h := &handle{s: s, jobs: make(chan func()), logicalID: l.ID, source: inst.ID}
			h.state.Cwd = cwd
			r := &h.routes
			r.presentation.read = evidenceLoading // no unrelated callbacks on the test mailbox
			w, err := r.controller.Open(ctx, reg, inst.ID, driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &key})
			require.NoError(t, err)
			defer w.Close()
			defer func() { cancel(); h.ops.Wait() }()
			r.writer, r.epoch, r.active = w, 1, route.RouteID
			r.turns = map[string][]catalog.Operation{"": {{ID: "original"}}}
			j := &routeInput{op: op, member: catalog.NativeRef{Instance: inst.ID, Key: key}, route: route, v: proto.SubmitParams{Text: "once", Intent: "steer"}}
			r.sending = j
			h.dispatchBound(j)
			// The actor has not consumed the model result yet. Same writer,
			// epoch, route and settings, but not necessarily the same run.
			switch mode {
			case "settling":
				h.settleRouteTurn(w, "", true)
			case "ended":
				delete(r.turns, "")
			case "replaced":
				r.turns[""] = []catalog.Operation{{ID: "replacement"}}
			}
			reviewGuardPost(t, h)
			if r.sending != nil {
				reviewGuardPost(t, h) // native receipt
			}
			got, err := idx.Operation(ctx, op.ID)
			require.NoError(t, err)
			if mode == "active" {
				require.That(t, got.State == "accepted" && f.Counts().NativeSends == 1, got, f.Counts())
			} else {
				require.That(t, got.State == "failed" && got.Reason == "active_route_mismatch" && f.Counts().NativeSends == 0, got, f.Counts())
			}
			if mode == "settling" {
				require.That(t, r.settle.retryChan() != nil, "missing idle retry while the steer was pending")
				h.clearRouteSettlement()
				require.That(t, r.settle.retryChan() == nil, "old writer left a retry behind")
			}
		})
	}
}
