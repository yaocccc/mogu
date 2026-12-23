//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func (w *wire) routesByBackend(cwd string) map[string]string {
	w.t.Helper()
	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": cwd})
	routes := map[string]string{}
	for _, r := range preview.Routes {
		routes[r.BackendID] = r.RouteID
	}
	return routes
}

// Match the last route for a backend, optionally restricted to one model.
func routeIDFor(preview proto.ModelsPreviewResult, backend, model string) string {
	var id string
	for _, r := range preview.Routes {
		if r.BackendID == backend && (model == "" || r.Model == model) {
			id = r.RouteID
		}
	}
	return id
}

func (w *wire) waitCompleted(t *testing.T, op *proto.OperationStatus, id string, timeout time.Duration, what string) {
	t.Helper()
	waitFor(t, timeout, what, func() bool {
		*op = callResult[proto.OperationStatus](w, proto.MethodOperationsGet, proto.OperationRef{OperationID: id})
		return op.State == "completed"
	})
}

func localInput(m proto.SessionMeta, route, id, text string) proto.SubmitParams {
	return proto.SubmitParams{Session: m.Session, ExpectedSelectionVersion: &m.SelectionVersion, LocalRoute: true, RouteID: route, OperationID: id, Intent: "next", Text: text}
}

func (e edgeFixture) local(v proto.SubmitParams) proto.OperationStatus {
	e.w.t.Helper()
	return callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, v)
}

func transferFakes(history []string, gauge *drivertest.WriterGauge, buffer int) func(string) *captureRouteFake {
	return func(id string) *captureRouteFake {
		d := drivertest.New(drivertest.Config{Namespace: id, PublicHistory: history, Gauge: gauge, Models: []driver.Model{{Provider: "p", ID: id}}})
		return &captureRouteFake{d, make(chan driver.Binding, buffer)}
	}
}

func fakeTransferConfig(t testing.TB, cwd string, a, b driver.Driver) daemon.Config {
	t.Helper()
	reg, err := driver.NewRegistry(driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: a}, driver.Instance{ID: "b", Kind: "fake", Health: driver.Ready, Driver: b})
	require.NoError(t, err)
	return daemon.Config{Token: "secret", Cwd: cwd, StateDir: cwd + "/state", Backends: reg, NoPlanUsage: true}
}
