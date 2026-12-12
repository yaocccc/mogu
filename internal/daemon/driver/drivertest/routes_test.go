package drivertest

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"testing"
)

func TestMultiBackendFakeRoutedWrites(t *testing.T) {
	model := driver.RouteModel{Model: driver.Model{Provider: "native", ID: "model"}, Thinking: []string{"low"}, Images: true}
	f := New(Config{RouteModels: []driver.RouteModel{model}})
	b, err := f.Open(t.Context(), driver.OpenRequest{CWD: t.TempDir(), Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	in := driver.Input{OperationID: "A", Provider: "native", Model: "model", Intent: "next", Thinking: "low", Images: []driver.Image{{MIMEType: "image/png", Data: "YQ=="}}}
	result := func(ok bool) {
		t.Helper()
		r, err := b.Send(t.Context(), in)
		require.Thatf(t, (!ok || (r.State == driver.Accepted && err == nil)) && (ok || (r.State == driver.NotWritten && err != nil)), "%s: %+v, %v", in.Intent, r, err)
	}
	result(true)
	in.OperationID = "B"
	result(false)
	in.Intent = "steer"
	in.Thinking = "bad"
	result(false)
	in.Thinking = "low"
	result(true)
	in.OperationID = "C"
	in.Intent = "followUp"
	result(true)
	in.Images[0].Data = "changed"
	ds := f.Dispatches()
	require.That(t, len(ds) == 3 && ds[0].Images[0].Data == "YQ==" && ds[1].Intent == "steer" && ds[2].Intent == "followUp", ds)
	ds[0].Images[0].Data = "changed again"
	require.That(t, f.Dispatches()[0].Images[0].Data == "YQ==", "mutable dispatch observation")
}
