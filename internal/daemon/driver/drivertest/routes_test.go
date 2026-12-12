package drivertest

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"testing"
)

func TestMultiBackendFakeRoutedWrites(t *testing.T) {
	model := driver.RouteModel{Model: driver.Model{Provider: "native", ID: "model"}, Thinking: []string{"low"}, Images: true}
	f := New(Config{RouteModels: []driver.RouteModel{model}})
	b, err := f.Open(t.Context(), driver.OpenRequest{CWD: t.TempDir(), Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	in := driver.Input{OperationID: "A", Provider: "native", Model: "model", Intent: "next", Thinking: "low", Images: []driver.Image{{MIMEType: "image/png", Data: "YQ=="}}}
	result := func(ok bool) {
		t.Helper()
		r, err := b.Send(t.Context(), in)
		if ok && (r.State != driver.Accepted || err != nil) || !ok && (r.State != driver.NotWritten || err == nil) {
			t.Fatalf("%s: %+v, %v", in.Intent, r, err)
		}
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
	if len(ds) != 3 || ds[0].Images[0].Data != "YQ==" || ds[1].Intent != "steer" || ds[2].Intent != "followUp" {
		t.Fatal(ds)
	}
	ds[0].Images[0].Data = "changed again"
	if f.Dispatches()[0].Images[0].Data != "YQ==" {
		t.Fatal("mutable dispatch observation")
	}
}
