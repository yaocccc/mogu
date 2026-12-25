package daemon

import (
	"context"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type answeringDriver struct {
	driver.Driver
	answerErr error
}
type answeringBinding struct {
	driver.Binding
	answerErr error
}

func (d answeringDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Driver.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return answeringBinding{b, d.answerErr}, nil
}
func (b answeringBinding) Answer(context.Context, driver.Answer) error { return b.answerErr }

func TestSubmitRouteAnswerCleansUpWhileReleasing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		answerErr  error
		wantActive bool
	}{
		{"accepted", nil, false},
		{"not_written", driver.ErrAnswerNotWritten, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, err := driver.NewRegistry(driver.Instance{
				ID: "worker", Kind: "test", Driver: answeringDriver{drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"}), tc.answerErr}, Health: driver.Ready,
			})
			require.NoError(t, err)
			h := newHandle(&Server{ctx: t.Context()}, "", "/work")
			w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{CWD: "/work", Epoch: 1})
			require.NoError(t, err)
			defer w.Close()

			h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
			h.routes.trustDir = trustDirectory{path: "/work"}
			dlg := &routeDialog{
				writer: w,
				key:    driver.Answer{ID: "dlg-1", Source: w.Source(), TurnID: "t1"},
				view:   proto.Dialog{ID: "pub-1", BindingEpoch: 1, Method: "confirm", TrustDirectory: "/work"},
				phase:  dialogClaimed,
			}
			h.interaction.dialogs = map[string]*routeDialog{"pub-1": dlg}
			_, ok := h.routes.beginRelease()
			require.That(t, ok)

			var replyErr error
			h.submitRouteAnswer(dlg, driver.Answer{ID: "dlg-1", Source: w.Source(), TurnID: "t1", ApproveOnce: true}, func(err error) { replyErr = err })
			reviewGuardPost(t, h)
			h.ops.Wait()
			require.That(t, replyErr != nil, "expected stale_binding reply")
			require.Thatf(t, h.routes.trustPending == 0, "trustPending leaked: %d", h.routes.trustPending)
			require.Thatf(t, h.interaction.active() == tc.wantActive, "interaction active=%v want %v", h.interaction.active(), tc.wantActive)
			if tc.wantActive {
				require.That(t, len(h.interaction.visible) == 1 && dlg.phase == dialogManualRetry, dlg.phase, h.interaction.visible)
			}
		})
	}
}

func TestHandleDialogSteerRetryAndStaleTurn(t *testing.T) {
	reg, err := driver.NewRegistry(driver.Instance{
		ID: "worker", Kind: "test", Driver: drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"}), Health: driver.Ready,
	})
	require.NoError(t, err)
	h := newHandle(&Server{ctx: t.Context()}, "", "/work")
	w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{CWD: "/work", Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
	h.routes.active = "route-1"
	p := &peer{ctx: t.Context()}

	// 1. Target turn active, but another send is in flight -> Finish(false) + manual retry.
	h.routes.turns = map[string][]catalog.Operation{"t1": {{ID: "op1"}}}
	h.routes.sending = &routeInput{}
	dlg := &routeDialog{
		writer: w,
		key:    driver.Answer{ID: "dlg-retry", Source: w.Source(), TurnID: "t1"},
		view:   proto.Dialog{ID: "pub-retry", BindingEpoch: 1, Method: "input"},
		phase:  dialogClaimed,
	}
	h.interaction.dialogs = map[string]*routeDialog{"pub-retry": dlg}
	var gotConsumed *bool
	var replyErr error
	h.handleDialogSteer(p, dlg, "pub-retry", &driver.SteerAction{
		TurnID: "t1",
		Text:   "> Q?\n\nA",
		Finish: func(consumed bool) { gotConsumed = &consumed },
	}, func(err error) { replyErr = err })
	require.That(t, gotConsumed != nil && !*gotConsumed, gotConsumed)
	require.That(t, replyErr != nil && h.interaction.active() && len(h.interaction.visible) == 1 && dlg.phase == dialogManualRetry, replyErr, dlg.phase)

	// 2. Target turn already ended -> Finish(true) + errDialogNotPending.
	h.routes.turns = nil
	h.routes.sending = nil
	dlg2 := &routeDialog{
		writer: w,
		key:    driver.Answer{ID: "dlg-stale", Source: w.Source(), TurnID: "t1"},
		view:   proto.Dialog{ID: "pub-stale", BindingEpoch: 1, Method: "input"},
		phase:  dialogClaimed,
	}
	h.interaction.dialogs = map[string]*routeDialog{"pub-stale": dlg2}
	h.interaction.visible = nil
	gotConsumed, replyErr = nil, nil
	h.handleDialogSteer(p, dlg2, "pub-stale", &driver.SteerAction{
		TurnID: "t1",
		Text:   "> Q?\n\nA",
		Finish: func(consumed bool) { gotConsumed = &consumed },
	}, func(err error) { replyErr = err })
	require.That(t, gotConsumed != nil && *gotConsumed, gotConsumed)
	require.That(t, replyErr == errDialogNotPending && !h.interaction.active(), replyErr)
}
