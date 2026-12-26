package daemon

import (
	"context"
	"testing"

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
				view:   proto.Dialog{ID: "pub-1", BindingEpoch: 1, Method: "confirm", TrustSession: true},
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
			require.Thatf(t, !h.routes.sessionTrusted, "releasing writer granted session trust")
			require.Thatf(t, h.routes.trustPending == 0, "trustPending leaked: %d", h.routes.trustPending)
			require.Thatf(t, h.interaction.active() == tc.wantActive, "interaction active=%v want %v", h.interaction.active(), tc.wantActive)
			if tc.wantActive {
				require.That(t, len(h.interaction.visible) == 1 && dlg.phase == dialogManualRetry, dlg.phase, h.interaction.visible)
			}
		})
	}
}
