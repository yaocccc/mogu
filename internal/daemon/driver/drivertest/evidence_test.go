package drivertest_test

import (
	"context"
	"errors"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
	"testing"
)

func TestMultiBackendFakeNativeEvidence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := drivertest.New(drivertest.Config{})
	b, err := f.Open(ctx, driver.OpenRequest{CWD: "/project", Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	key := b.Source().Key
	p := b.(interface {
		ConfirmIdle(context.Context) (bool, error)
	})
	idle := func(want bool) {
		t.Helper()
		ok, e := p.ConfirmIdle(ctx)
		require.That(t, e == nil && ok == want, ok, e)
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
	require.That(t, r.State == driver.Accepted, r)
	idle(false)
	require.NoError(t, f.AppendAssistant(key, r.TurnID, "assistant1", "done"))
	if e := f.AppendAssistant(key, r.TurnID, "assistant1", "overwrite"); !errors.Is(e, driver.ErrHistory) {
		t.Fatal(e)
	}
	require.NoError(t, f.Emit(b, driver.Event{Kind: driver.ApprovalRequested, ItemID: "dialog"}))
	require.NoError(t, f.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: r.TurnID}))
	idle(false)
	require.NoError(t, f.Emit(b, driver.Event{Kind: driver.ApprovalEnded, ItemID: "dialog"}))
	idle(true)
	other := f.Seed("other", "/other", "", nil)
	h0, e := f.ReadHistory(ctx, key, driver.Span{Through: r.MessageID})
	require.That(t, e == nil && h0.Through == r.MessageID && h0.Fingerprint != "", h0, e)
	tailSpan := driver.Span{After: r.MessageID, Through: "assistant1"}
	h1, e := f.ReadHistory(ctx, key, tailSpan)
	require.That(t, e == nil && len(h1.Records) == 1 && h1.Records[0].Text == "done" && h1.Records[0].Parent == r.MessageID && f.HistoryReads(key) == 2 && f.HistoryReads(other) == 0 && f.Counts().HistoryReads == 2, h1, e, f.Counts())
	tailSpan.Fingerprint = h1.Fingerprint
	f.Seed(key.ID, "/project", "assistant1", []driver.Record{{ID: r.MessageID, Role: "user", Text: "changed"}, {ID: "assistant1", Parent: r.MessageID, Role: "assistant", Text: "done"}})
	if h, e := f.ReadHistory(ctx, key, tailSpan); len(h.Records) != 0 || !errors.Is(e, driver.ErrHistory) {
		t.Fatal(h, e)
	}
	f.Plan("lost", drivertest.Script{AfterWrite: drivertest.Gate{Err: errors.New("lost acknowledgement")}})
	if _, e := b.Send(ctx, driver.Input{OperationID: "lost", Text: "?"}); !errors.Is(e, driver.ErrDeliveryUnknown) {
		t.Fatal(e)
	}
	idle(false)
}
