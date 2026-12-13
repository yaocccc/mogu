package daemon_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSettleBeforeSubmitReply(t *testing.T) {
	cwd := t.TempDir()
	fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "scope", Models: []driver.Model{{Provider: "p", ID: "m"}}})
	capture := &captureRouteFake{fake, make(chan driver.Binding, 1)}
	reg, err := driver.NewRegistry(driver.Instance{ID: "local", Kind: "fake", Driver: capture, Health: driver.Ready})
	require.NoError(t, err)
	f, _ := recoveryDaemon(t, daemon.Config{Token: "secret", Cwd: cwd, StateDir: filepath.Join(cwd, "state"), Backends: reg, NoPlanUsage: true})
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	pv := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	route := pv.Routes[0].RouteID
	o := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{Cwd: cwd, RouteID: route, CreationID: "create"})
	h := a.snapshot(o.Session.Session).Meta
	b.snapshot(h.Session)
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	fake.Plan("early", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: gate}})
	request := a.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h.Session, RouteID: route, OperationID: "early", ExpectedSelectionVersion: &h.SelectionVersion, Intent: "next", Text: "one"})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("not accepted")
	}
	binding := <-capture.opened
	// The following dialog is an observable FIFO barrier on the event stream:
	// the actor must have consumed turn-1's end before the ACK is released.
	for _, ev := range []driver.Event{{Kind: driver.TurnEnded, TurnID: "turn-1"}, {Kind: driver.ApprovalRequested, TurnID: "turn-1", Dialog: &driver.Dialog{ID: "barrier", Method: "confirm", Title: "barrier"}}} {
		require.NoError(t, fake.Emit(binding, ev))
	}
	b.until(h.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	close(gate)
	var op proto.OperationStatus
	if er := a.wait(request, &op); er != nil || op.State != "completed" || op.Seq != 8 {
		t.Fatal(op, er)
	}
	got := callResult[proto.OperationStatus](b, proto.MethodOperationsGet, proto.OperationRef{OperationID: "early"})
	require.That(t, got == op, got, op)
	for _, ev := range b.events {
		var other proto.OperationStatus
		if ev.Event == proto.EventSessionOperationChanged && json.Unmarshal(ev.Data, &other) == nil && other == op {
			return
		}
	}
	t.Fatal("subscriber missed terminal status")
}
