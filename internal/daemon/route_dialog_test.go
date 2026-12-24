package daemon

import (
	"context"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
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
	return answeringBinding{Binding: b, answerErr: d.answerErr}, nil
}

func (b answeringBinding) Answer(context.Context, driver.Answer) error { return b.answerErr }

func TestSubmitRouteAnswerCleansUpWhileReleasing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		answerErr  error
		wantActive bool
	}{
		{name: "accepted", answerErr: nil, wantActive: false},
		{name: "not_written", answerErr: driver.ErrAnswerNotWritten, wantActive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := New(Config{Token: "test", StateDir: privateStateDir(t), BackendConfigs: []BackendConfig{}, NoPlanUsage: true})
			require.NoError(t, err)
			defer func() { require.NoError(t, s.Close()) }()

			f := drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"})
			reg, err := driver.NewRegistry(driver.Instance{
				ID: "worker", Kind: "test", Driver: answeringDriver{Driver: f, answerErr: tc.answerErr}, Health: driver.Ready,
			})
			require.NoError(t, err)
			var ctrl execution.Controller
			w, err := ctrl.Open(t.Context(), reg, "worker", driver.OpenRequest{CWD: "/work", Epoch: 1})
			require.NoError(t, err)
			defer w.Close()

			h := newHandle(s, "", "/work")
			h.routes.writer = w
			h.routes.writerInstance = "worker"
			h.routes.epoch = 1
			h.routes.trustDir = trustDirectory{path: "/work"}

			dlg := &routeDialog{
				writer: w,
				key:    driver.Answer{ID: "dlg-1", Source: w.Source(), TurnID: "t1"},
				view:   proto.Dialog{ID: "pub-1", BindingEpoch: 1, Method: "confirm", TrustDirectory: "/work"},
				phase:  dialogClaimed,
			}
			h.interaction.dialogs = map[string]*routeDialog{"pub-1": dlg}

			// Mark writer as releasing before the trust-grant answer callback runs.
			_, ok := h.routes.beginRelease()
			require.That(t, ok)

			replied := make(chan error, 1)
			done := make(chan struct{})
			go func() {
				defer close(done)
				fn := <-h.jobs
				fn()
			}()
			h.submitRouteAnswer(dlg, driver.Answer{ID: "dlg-1", Source: w.Source(), TurnID: "t1", ApproveOnce: true}, func(err error) {
				replied <- err
			})
			<-done
			h.ops.Wait()
			replyErr := <-replied
			require.That(t, replyErr != nil, "expected stale_binding reply")
			require.Thatf(t, h.routes.trustPending == 0, "trustPending leaked: %d", h.routes.trustPending)
			require.Thatf(t, h.interaction.active() == tc.wantActive, "interaction active=%v want %v", h.interaction.active(), tc.wantActive)
			if tc.wantActive {
				require.That(t, len(h.interaction.visible) == 1 && dlg.phase == dialogManualRetry, dlg.phase, h.interaction.visible)
			}
		})
	}
}
