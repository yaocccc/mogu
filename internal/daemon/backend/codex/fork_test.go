//go:build unix

package codex

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

func TestColdFork(t *testing.T) {
	for _, mode := range []string{`{}`, `{"historyMode":"paginated","pageSize":1,"partialTurns":true}`} {
		t.Run(mode, func(t *testing.T) {
			r, b := openConfigured(t, mode)
			ctx := t.Context()
			for _, msg := range []string{"same", "same", "not copied"} {
				_, err := b.Send(ctx, input(msg))
				require.NoError(t, err)
				waitKind(t, b, driver.TurnEnded)
			}
			h, err := b.ReadLiveHistory(ctx, "")
			require.NoError(t, err)
			req := driver.ForkRequest{Key: b.src.Key, CWD: r.cwd, Entry: h.Records[2].ID,
				TrackUsers: map[string]bool{h.Records[0].ID: true, h.Records[4].ID: true}}
			require.NoError(t, b.Close())
			res, err := r.d.Fork(ctx, req)
			require.NoError(t, err)
			child := res.Metadata.Key
			require.That(t, child != req.Key && res.Metadata.CWD == r.cwd && res.Turn == 2, res)
			require.That(t, r.count(t, "thread/fork") == 1 && r.count(t, "create") == 1 && r.count(t, "thread/resume") == 0 && r.count(t, "turn/start") == 3, "cold fork opened a writer or sent input")
			seen := false
			err = r.d.NewMetadataWalk()(ctx, func(m driver.Metadata, _ int64, parent *driver.NativeKey) error {
				if m.Key == child {
					seen = parent != nil && *parent == req.Key
				}
				return nil
			})
			require.That(t, seen && err == nil, "missing persisted lineage", err)
			fork := r.open(t, &child)
			prefix, err := fork.ReadLiveHistory(ctx, "")
			require.NoError(t, err)
			require.That(t, len(prefix.Records) == 4 && prefix.Records[2].ID != req.Entry && prefix.Records[3].Text == "fixture answer", prefix)
			require.That(t, len(res.CopiedUsers) == 1 && res.CopiedUsers[0] == prefix.Records[0].ID, res.CopiedUsers)
			_, err = fork.Send(ctx, input("child only"))
			require.NoError(t, err)
			waitKind(t, fork, driver.TurnEnded)
			src, err := r.d.ReadHistory(ctx, req.Key, driver.Span{})
			require.That(t, err == nil && src.Fingerprint == h.Fingerprint && len(src.Records) == 6, err, src)
		})
	}
}

func TestLiveForkDuringLaterTurn(t *testing.T) {
	r := setup(t)
	reg, err := driver.NewRegistry(driver.Instance{ID: "native", Kind: "codex", Health: driver.Ready, Driver: r.d})
	require.NoError(t, err)
	var c execution.Controller
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, err := c.Open(ctx, reg, "native", driver.OpenRequest{Epoch: 1, CWD: r.cwd})
	require.NoError(t, err)
	defer s.Close()
	wait := func(kind driver.EventKind) driver.Event {
		t.Helper()
		for {
			select {
			case e, ok := <-s.Events():
				require.That(t, ok && e.Source == s.Source(), e)
				if e.Kind == kind {
					return e
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	_, err = s.Send(ctx, input("finished"))
	require.NoError(t, err)
	wait(driver.TurnEnded)
	r.config(t, `{"holdTurn":true}`)
	active, err := s.Send(ctx, input("active"))
	require.NoError(t, err)
	wait(driver.TurnStarted)
	h, err := s.ReadLiveHistory(ctx, "")
	require.NoError(t, err)
	req := driver.ForkRequest{Key: s.Source().Key, CWD: r.cwd, Entry: h.Records[2].ID}
	_, err = s.Fork(ctx, req)
	require.That(t, errors.Is(err, driver.ErrForkBusyTurn), err)
	req.Entry = h.Records[0].ID
	res, err := s.Fork(ctx, req)
	require.That(t, err == nil && res.Turn == 1 && res.Metadata.Key != req.Key, err, res)
	require.NoError(t, s.Stop(ctx))
	end := wait(driver.TurnEnded)
	require.That(t, end.TurnID == active.TurnID && end.Outcome == driver.TurnInterrupted, end)
	req.Entry = h.Records[2].ID
	_, err = s.Fork(ctx, req)
	require.That(t, errors.Is(err, driver.ErrForkIncompleteReply) && r.count(t, "thread/fork") == 1, err)
}

func TestForkRejectsUnverifiedSource(t *testing.T) {
	r := setup(t)
	b := r.open(t, nil)
	r.config(t, `{"failTurn":true}`)
	_, err := b.Send(t.Context(), input("failure"))
	require.NoError(t, err)
	waitKind(t, b, driver.TurnEnded)
	h, err := b.ReadLiveHistory(t.Context(), "")
	require.NoError(t, err)
	req := driver.ForkRequest{Key: b.src.Key, CWD: r.cwd, Entry: h.Records[0].ID}
	_, err = b.Fork(t.Context(), req)
	require.That(t, errors.Is(err, driver.ErrForkIncompleteReply), err)
	for _, entry := range []string{"", "not-native", h.Records[len(h.Records)-1].ID} {
		req.Entry = entry
		_, err = b.Fork(t.Context(), req)
		require.That(t, errors.Is(err, driver.ErrNotFound), err)
	}
	req.Entry = h.Records[0].ID
	req.CWD = r.root
	_, err = b.Fork(t.Context(), req)
	require.That(t, errors.Is(err, native.ErrOwnership), err)
	req.CWD = r.cwd
	b.sessionID = "different-session"
	_, err = b.Fork(t.Context(), req)
	require.That(t, errors.Is(err, native.ErrOwnership), err)
	require.NoError(t, b.Close())
	_, err = b.Fork(t.Context(), req)
	require.That(t, errors.Is(err, driver.ErrClosed), err)
	require.That(t, r.count(t, "thread/fork") == 0, "unverified fork dispatched")
}

func TestForkVerifiesDisplayedPrefixAndCurrentOwner(t *testing.T) {
	r := setup(t)
	b := r.open(t, nil)
	ctx := t.Context()
	for range 2 {
		_, err := b.Send(ctx, input("same"))
		require.NoError(t, err)
		waitKind(t, b, driver.TurnEnded)
	}
	h, err := b.ReadLiveHistory(ctx, "")
	require.NoError(t, err)
	req := driver.ForkRequest{Key: b.src.Key, CWD: r.cwd, Entry: h.Records[0].ID,
		Displayed: driver.Span{Through: h.Through, Fingerprint: "changed"}}
	checked := 0
	req.Validate = func(_ context.Context, latest bool) error {
		checked++
		require.That(t, !latest, "an earlier completed turn was treated as latest")
		return driver.ErrHistory
	}
	_, err = b.Fork(ctx, req)
	require.That(t, errors.Is(err, driver.ErrHistory) && checked == 0 && r.count(t, "thread/fork") == 0, "accepted a different displayed branch", checked, err)
	req.Displayed.Fingerprint = h.Fingerprint
	_, err = b.Fork(ctx, req)
	require.That(t, errors.Is(err, driver.ErrHistory) && checked == 1 && r.count(t, "thread/fork") == 0, "committed after the owner changed", checked, err)
}

func TestForkNoReplay(t *testing.T) {
	r := setup(t)
	b := r.open(t, nil)
	for range 2 {
		_, err := b.Send(t.Context(), input("source"))
		require.NoError(t, err)
		waitKind(t, b, driver.TurnEnded)
	}
	h, err := b.ReadLiveHistory(t.Context(), "")
	require.NoError(t, err)
	req := driver.ForkRequest{Key: b.src.Key, CWD: r.cwd, Entry: h.Records[0].ID}
	for i, tc := range []struct {
		cfg  string
		want error
	}{
		{`{"rejectFork":true}`, driver.ErrUnavailable},
		{`{"ignoreForkCutoff":true}`, driver.ErrDeliveryUnknown},
		{`{"wrongForkParent":true}`, driver.ErrDeliveryUnknown},
		{`{"lostForkAck":true}`, driver.ErrDeliveryUnknown},
	} {
		r.config(t, tc.cfg)
		out, err := b.Fork(t.Context(), req)
		require.That(t, reflect.DeepEqual(out, driver.ForkResult{}) && errors.Is(err, tc.want) && r.count(t, "thread/fork") == i+1, tc.cfg, out, err)
	}
	_, err = b.Send(t.Context(), input("source still writable"))
	require.NoError(t, err)
	waitKind(t, b, driver.TurnEnded)
}
