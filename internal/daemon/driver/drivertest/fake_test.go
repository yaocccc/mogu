package drivertest_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	dt "github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendDriverContract(t *testing.T) {
	dt.RunContract(t, func(t *testing.T) dt.Fixture {
		f := dt.New(dt.Config{})
		k := f.Seed("seed", "/project", "msg", []driver.Record{{ID: "msg", Role: "user", Text: "hello fixture"}})
		missing := k
		missing.ID = "missing"
		return dt.Fixture{Driver: f, Key: k, Missing: missing, CWD: "/project", Text: "hello fixture"}
	})
}

func open(t *testing.T, f *dt.Fake, req driver.OpenRequest) driver.Binding {
	t.Helper()
	b, err := f.Open(t.Context(), req)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	})
	return b
}
func history(t *testing.T, f *dt.Fake, key driver.NativeKey, span driver.Span) driver.History {
	t.Helper()
	h, err := f.ReadHistory(t.Context(), key, span)
	require.NoError(t, err)
	return h
}
func TestMultiBackendFakeWriterOverlap(t *testing.T) {
	g := new(dt.WriterGauge)
	f1, f2 := dt.New(dt.Config{Namespace: "A", Gauge: g}), dt.New(dt.Config{Namespace: "B", Gauge: g})
	b1 := open(t, f1, driver.OpenRequest{})
	b2 := open(t, f2, driver.OpenRequest{})
	require.That(t, b1.Source().Key != b2.Source().Key, "instances share an identity")
	require.NoError(t, b2.Close())
	require.NoError(t, b1.Close())
	if n, high := g.Counts(); n != 0 || high != 2 {
		t.Fatalf("writer gauge: current=%d peak=%d", n, high)
	}
}

func TestMultiBackendFakeCatalog(t *testing.T) {
	models := []driver.Model{{ID: "alpha", Name: "shared"}, {ID: "beta", Name: "shared"}}
	for _, ns := range []string{"storage:A", "storage:B"} {
		f := dt.New(dt.Config{Namespace: ns, PageSize: 1, Models: models, IDs: []string{"fixed:id"}})
		b := open(t, f, driver.OpenRequest{CWD: "/project"})
		k := b.Source().Key
		require.That(t, k.Namespace == ns && k.ID == "fixed:id", k)
		f.Seed("second", "/project", "", nil)
		m, err := f.Models(t.Context(), "/project")
		require.That(t, err == nil && slices.Equal(m, models), m, err)
		m[0].ID = "unrelated"
		m, _ = f.Models(t.Context(), "/project")
		require.That(t, slices.Equal(m, models), "catalog exposes mutable model slice")
		p, err := f.Discover(t.Context(), "")
		require.That(t, err == nil && len(p.Entries) == 1 && p.Entries[0].Key == k && p.Next != "", p, err)
		p, err = f.Discover(t.Context(), p.Next)
		require.That(t, err == nil && len(p.Entries) == 1 && p.Entries[0].Key.ID == "second" && p.Next == "", p, err)
		if c := f.Counts(); c.DiscoveryPages != 2 || c.HistoryReads != 0 || c.AcceptedTurns != 0 {
			t.Fatal(c)
		}
	}
}
func TestMultiBackendFakeHistory(t *testing.T) {
	f := dt.New(dt.Config{})
	tree := []driver.Record{{ID: "a", Role: "user", Text: "original"}, {ID: "b", Parent: "a", Role: "assistant"}, {ID: "sibling", Parent: "a"}}
	k := f.Seed("tree", "/project", "b", tree)
	tail := history(t, f, k, driver.Span{After: "a"})
	require.That(t, len(tail.Records) == 1 && tail.Records[0].ID == "b" && tail.Through == "b", tail)
	f.Seed("tree", "/project", "sibling", tree)
	sealed := history(t, f, k, driver.Span{Through: "b"})
	require.That(t, len(sealed.Records) == 2 && sealed.Fingerprint == tail.Fingerprint, sealed)
	if current := history(t, f, k, driver.Span{}); current.Through != "sibling" {
		t.Fatal(current)
	}
	sealed.Records[0].Text = "mutation"
	if h := history(t, f, k, driver.Span{Through: "b"}); h.Fingerprint != sealed.Fingerprint {
		t.Fatal("read history aliases native storage")
	}
	tree[0].Text = "external edit"
	f.Seed("tree", "/project", "b", tree)
	if h := history(t, f, k, driver.Span{After: "a"}); h.Fingerprint == tail.Fingerprint {
		t.Fatal("changed prefix not detected")
	}
	if _, err := f.ReadHistory(t.Context(), k, driver.Span{After: "sibling"}); !errors.Is(err, driver.ErrHistory) {
		t.Fatal("accepted unrelated start", err)
	}
	for _, invalid := range [][]driver.Record{{{ID: "b", Parent: "missing"}}, {{ID: "b", Parent: "b"}}, {{ID: "b"}, {ID: "b"}}} {
		f.Seed("tree", "/project", "b", invalid)
		if _, err := f.ReadHistory(t.Context(), k, driver.Span{}); !errors.Is(err, driver.ErrHistory) {
			t.Fatal("accepted invalid tree", err)
		}
	}
	if c := f.Counts(); c.HistoryReads != 9 || c.Opened != 0 || c.Writers != 0 {
		t.Fatal(c)
	}
}
func TestMultiBackendFakeCrashEvidence(t *testing.T) {
	crash := errors.New("scripted disconnect")
	for _, tc := range []struct {
		name            string
		script          dt.Script
		state           driver.Delivery
		writes, accepts int
	}{
		{"before-write", dt.Script{BeforeWrite: dt.Gate{Err: crash}}, driver.NotWritten, 0, 0},
		{"after-write", dt.Script{AfterWrite: dt.Gate{Err: crash}}, driver.Unknown, 1, 0},
		{"negative-reply", dt.Script{Reject: crash}, driver.Rejected, 1, 0},
		{"after-native-accept", dt.Script{AfterAccept: dt.Gate{Err: crash}}, driver.Unknown, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := dt.New(dt.Config{})
			b := open(t, f, driver.OpenRequest{})
			f.Plan("fault", tc.script)
			r, err := b.Send(t.Context(), driver.Input{OperationID: "fault", Text: "one"})
			require.That(t, errors.Is(err, crash) && r.State == tc.state && errors.Is(err, driver.ErrDeliveryUnknown) == (tc.state == driver.Unknown), r, err)
			h := history(t, f, b.Source().Key, driver.Span{})
			require.That(t, len(h.Records) == tc.accepts, h)
			c := f.Counts()
			require.That(t, c.NativeSends == tc.writes && c.AcceptedTurns == tc.accepts && c.Created == 1 && c.Opened == 1 && c.HistoryReads == 1 && c.MaxWriters == 1, c)
		})
	}
}

type result struct {
	receipt driver.Receipt
	err     error
}

func send(ctx context.Context, b driver.Binding, op string) <-chan result {
	ch := make(chan result, 1)
	go func() { r, err := b.Send(ctx, driver.Input{OperationID: op, Text: op}); ch <- result{r, err} }()
	return ch
}
func receive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case x, ok := <-ch:
		require.That(t, ok, "closed channel")
		return x
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T
		return zero
	}
}
func TestMultiBackendFakeControlledReplies(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	f := dt.New(dt.Config{})
	b := open(t, f, driver.OpenRequest{CWD: "/project", Epoch: 1})
	k := b.Source().Key
	entered, release := make(chan struct{}), make(chan struct{})
	f.Plan("delayed", dt.Script{AfterAccept: dt.Gate{Entered: entered, Release: release}})
	delayed := send(ctx, b, "delayed")
	receive(t, ctx, entered)
	fast := receive(t, ctx, send(ctx, b, "fast"))
	require.That(t, fast.err == nil && fast.receipt.State == driver.Accepted, fast)
	// Native order is the opposite of the observed reply order.
	h := history(t, f, k, driver.Span{})
	require.That(t, len(h.Records) == 2 && h.Records[0].Text == "delayed" && h.Records[1].ID == fast.receipt.MessageID, h)
	close(release)
	if got := receive(t, ctx, delayed); got.err != nil || got.receipt.MessageID != h.Records[0].ID {
		t.Fatal(got)
	}
	require.NoError(t, f.Emit(b, driver.Event{Kind: driver.ApprovalRequested, ItemID: "confirm"}))
	require.NoError(t, f.Emit(b, driver.Event{Kind: driver.ApprovalEnded, ItemID: "confirm"}))
	require.NoError(t, b.Stop(ctx))
	if _, err := f.Open(ctx, driver.OpenRequest{CWD: "/project", Resume: &k, Epoch: 2}); !errors.Is(err, driver.ErrBusy) {
		t.Fatal(err)
	}
	require.NoError(t, b.Close())
	next := open(t, f, driver.OpenRequest{CWD: "/project", Resume: &k, Epoch: 2})
	var seq uint64
	var kinds []driver.EventKind
	for e := range b.Events() {
		seq++
		require.That(t, e.Source == b.Source() && e.Source != next.Source() && e.Seq == seq, e)
		kinds = append(kinds, e.Kind)
	}
	if !slices.Equal(kinds, []driver.EventKind{driver.IdentityReady, driver.TurnStarted, driver.TurnStarted, driver.ApprovalRequested, driver.ApprovalEnded, driver.TurnEnded, driver.TurnEnded}) {
		t.Fatal(kinds)
	}
	if err := f.Emit(b, driver.Event{Kind: driver.BindingError}); !errors.Is(err, driver.ErrClosed) {
		t.Fatal(err)
	}
	identity := receive(t, ctx, next.Events())
	require.That(t, identity.Kind == driver.IdentityReady && identity.Source == next.Source() && identity.Seq == 1, identity)
	if c := f.Counts(); c.Writers != 1 || c.MaxWriters != 1 || c.Created != 1 || c.Opened != 2 || c.Stops != 1 {
		t.Fatal(c)
	}
}
func TestMultiBackendFakeBlockedWrite(t *testing.T) {
	for _, closeWriter := range []bool{false, true} {
		t.Run(fmt.Sprintf("close=%t", closeWriter), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			f := dt.New(dt.Config{})
			b := open(t, f, driver.OpenRequest{})
			entered := make(chan struct{})
			f.Plan("blocked", dt.Script{BeforeWrite: dt.Gate{Entered: entered, Release: make(chan struct{})}})
			call, abort := context.WithCancel(ctx)
			defer abort()
			pending := send(call, b, "blocked")
			receive(t, ctx, entered)
			if c := f.Counts(); c.NativeSends != 0 {
				t.Fatal(c)
			}
			want := error(context.Canceled)
			if closeWriter {
				require.NoError(t, b.Close())
				want = driver.ErrClosed
			} else {
				abort()
			}
			r := receive(t, ctx, pending)
			require.That(t, errors.Is(r.err, want) && r.receipt.State == driver.NotWritten, r)
			if c := f.Counts(); c.AcceptedTurns != 0 || c.NativeSends != 0 {
				t.Fatal(c)
			}
		})
	}
}
