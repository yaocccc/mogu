package drivertest_test

import (
	"context"
	"errors"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"testing"
)

func TestMultiBackendFakeNativeEvidence(t *testing.T) {
	ctx := t.Context()
	f := drivertest.New(drivertest.Config{})
	b, err := f.Open(ctx, driver.OpenRequest{CWD: "/project", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	key := b.Source().Key
	p := b.(interface {
		ConfirmIdle(context.Context) (bool, error)
	})
	idle := func(want bool) {
		t.Helper()
		ok, e := p.ConfirmIdle(ctx)
		if e != nil || ok != want {
			t.Fatal(ok, e)
		}
	}
	idle(true)
	gate := make(chan struct{})
	release := make(chan struct{})
	f.Plan("send", drivertest.Script{BeforeWrite: drivertest.Gate{Entered: gate, Release: release}})
	result := make(chan driver.Receipt, 1)
	go func() { r, _ := b.Send(ctx, driver.Input{OperationID: "send", Text: "new request"}); result <- r }()
	<-gate
	idle(false)
	close(release)
	r := <-result
	if r.State != driver.Accepted {
		t.Fatal(r)
	}
	idle(false)
	if e := f.AppendAssistant(key, r.TurnID, "assistant1", "done"); e != nil {
		t.Fatal(e)
	}
	if e := f.AppendAssistant(key, r.TurnID, "assistant1", "overwrite"); !errors.Is(e, driver.ErrHistory) {
		t.Fatal(e)
	}
	if e := f.Emit(b, driver.Event{Kind: driver.ApprovalRequested, ItemID: "dialog"}); e != nil {
		t.Fatal(e)
	}
	if e := f.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: r.TurnID}); e != nil {
		t.Fatal(e)
	}
	idle(false)
	if e := f.Emit(b, driver.Event{Kind: driver.ApprovalEnded, ItemID: "dialog"}); e != nil {
		t.Fatal(e)
	}
	idle(true)
	other := f.Seed("other", "/other", "", nil)
	spans := []driver.Span{{Through: r.MessageID}, {After: r.MessageID, Through: "assistant1"}}
	h, e := driver.ReadSpans(ctx, f, key, spans)
	if e != nil || len(h) != 2 || len(h[1].Records) != 1 || h[1].Records[0].Text != "done" || h[1].Records[0].Parent != r.MessageID || f.HistoryReads(key) != 1 || f.HistoryReads(other) != 0 || f.Counts().HistoryReads != 1 {
		t.Fatal(h, e, f.Counts())
	}
	spans[1].Fingerprint = h[1].Fingerprint
	f.Seed(key.ID, "/project", "assistant1", []driver.Record{{ID: r.MessageID, Role: "user", Text: "changed"}, {ID: "assistant1", Parent: r.MessageID, Role: "assistant", Text: "done"}})
	if h, e := driver.ReadSpans(ctx, f, key, spans); h != nil || !errors.Is(e, driver.ErrHistory) {
		t.Fatal(h, e)
	}
	f.Plan("lost", drivertest.Script{AfterWrite: drivertest.Gate{Err: errors.New("lost acknowledgement")}})
	if _, e := b.Send(ctx, driver.Input{OperationID: "lost", Text: "?"}); !errors.Is(e, driver.ErrDeliveryUnknown) {
		t.Fatal(e)
	}
	idle(false)
}
