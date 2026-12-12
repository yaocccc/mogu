package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
)

func TestReconcileCodexDiscardsPriorEpoch(t *testing.T) {
	ctx := t.Context()
	idx, err := catalog.Open("")
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	f := drivertest.New(drivertest.Config{Kind: "codex"})
	cwd := t.TempDir()
	key := f.Seed("thread", cwd, "", nil)
	reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: f, Health: driver.Ready})
	if err != nil {
		t.Fatal(err)
	}
	l, _, err := idx.Observe(ctx, "cx", driver.Metadata{Key: key, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	l, err = idx.SelectRoute(ctx, l.ID, "route", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = idx.RegisterOperation(ctx, catalog.Operation{ID: "sent", LogicalID: l.ID, Route: "route", Intent: "next", Version: l.SelectionVersion}, []byte("once"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][3]string{{"registered", "send_attempting", ""}, {"send_attempting", "accepted", "turn"}} {
		if _, err = idx.AdvanceOperation(ctx, "sent", p[0], p[1], p[2], ""); err != nil {
			t.Fatal(err)
		}
	}
	if err = idx.RecoverOperations(ctx); err != nil {
		t.Fatal(err)
	}
	if err = f.SetTurnEvidence(key, "turn", driver.TurnInProgress); err != nil {
		t.Fatal(err)
	}
	workerCtx, cancel := context.WithCancel(ctx)
	h := &handle{s: &Server{ctx: workerCtx, backends: reg, index: idx}, jobs: make(chan func()), logicalID: l.ID, logicalOnly: true, coldMember: catalog.Member{Instance: "cx", Key: key, Availability: "available"}}
	defer func() { cancel(); h.ops.Wait() }()
	posted := func() func() {
		t.Helper()
		select {
		case cb := <-h.jobs:
			return cb
		case <-time.After(3 * time.Second):
			t.Fatal("no actor result")
			return nil
		}
	}
	h.reconcilePiTail()
	first := posted()
	if _, err = f.AcquireIdle(ctx, key); !errors.Is(err, driver.ErrBusy) {
		t.Fatal("proof released before actor commit", err)
	}
	h.routes.epoch++ // a later binding came and went before the actor consumed this result
	first()
	second := posted() // proof for the new generation; not yet committed
	op, err := idx.Operation(ctx, "sent")
	if err != nil || op.State != "accepted" || op.Reason != "terminal_unknown" {
		t.Fatal(op, err)
	}
	h.retired = true
	second()
	proof, err := f.AcquireIdle(ctx, key)
	if err != nil {
		t.Fatal("probe leaked", err)
	}
	proof.Close()
}
