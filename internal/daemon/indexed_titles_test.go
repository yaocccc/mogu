package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func waitIndexedTitle[T any](t *testing.T, ch <-chan T, timeout time.Duration, failure string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(timeout):
		t.Fatal(failure)
		var zero T
		return zero
	}
}

// Observe both sides of alias reconciliation without wrapping the authoritative
// driver: ProbeMetadata checks the daemon context, and MatchesFile reads Sys
// from the handle's selected inode. Notifications need only the Done channel.
type titleProbeContext struct {
	context.Context
	calls atomic.Int32
}

func (c *titleProbeContext) Err() error {
	c.calls.Add(1)
	return c.Context.Err()
}

type titleProbeCounter struct {
	os.FileInfo
	calls atomic.Int32
}

func (st *titleProbeCounter) Sys() any {
	st.calls.Add(1)
	return st.FileInfo.Sys()
}

func TestIndexedTitleChangeDoesNotProbeLiveHandles(t *testing.T) {
	s := &Server{}
	h := newHandle(s, "", "")
	bindColdPiHistory(t, h)
	openLivePiWriter(t, h, h.nativeRef.Key)
	s.handles = map[string]*handle{h.id: h}
	s.update(h, proto.SessionInfo{Session: h.id, LogicalID: h.logicalID, File: h.file, Phase: h.phase}, h.firstMessage())
	require.That(t, len(s.live) == 1)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		probe := &titleProbeContext{Context: ctx}
		selected := &titleProbeCounter{FileInfo: h.selected}
		s.ctx, h.selected = probe, selected
		_, store, ok := s.primaryFileInstance()
		require.That(t, ok)
		require.NoError(t, store.ProbeMetadata(s.ctx, h.nativeRef.Key))
		require.That(t, probe.calls.Swap(0) > 0, "metadata probe was not observed")
		require.That(t, store.MatchesFile(h.nativeRef.Key, h.selected) && selected.calls.Swap(0) > 0, "live alias check was not observed")

		a := &peer{ctx: ctx, out: make(chan outgoing, 2)}
		b := &peer{ctx: ctx, out: make(chan outgoing, 2)}
		s.peers = map[*peer]bool{a: true, b: true}
		s.titles.changed = make(chan struct{}, 1)
		go s.notifyIndexedTitles()
		s.titles.changed <- struct{}{}
		checkBoth := func(source string) {
			t.Helper()
			for _, p := range []*peer{a, b} {
				msg := waitIndexedTitle(t, p.out, time.Second, "missing index notification")
				var f proto.Frame
				require.NoError(t, json.Unmarshal(msg.data, &f))
				require.That(t, f.Event == proto.EventSessionsChanged && len(p.out) == 0, "expected one index notification per peer")
			}
			synctest.Wait()
			require.That(t, len(a.out) == 0 && len(b.out) == 0, source, "duplicate index notification")
			require.That(t, probe.calls.Load() == 0 && selected.calls.Load() == 0, source, "probed a live alias", probe.calls.Load(), selected.calls.Load())
		}
		checkBoth("title-only refresh")
		// The removed direct-file reconciler explicitly excluded controllers.
		s.notifyIndexedSessions()
		checkBoth("native discovery")
	})
}

type delayedTitleReader struct {
	driver.Driver
	cache   driver.TitleCache
	batches chan []driver.TitleRequest
	release chan struct{}
}

func (*delayedTitleReader) Namespace() string { return "test" }

func (d *delayedTitleReader) CachedTitle(r driver.TitleRequest) (driver.Title, bool) {
	return d.cache.Cached(r)
}

func (d *delayedTitleReader) ReadTitles(ctx context.Context, page []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	select {
	case d.batches <- page:
	case <-ctx.Done():
		return nil
	}
	select {
	case <-ctx.Done():
		return nil
	case <-d.release:
	}
	found := make(map[driver.NativeKey]driver.Title)
	for _, r := range page {
		if r.Key.ID != "failed" {
			title := driver.Title{FirstMessage: "background result"}
			d.cache.Put(r, r.Modified, 0, title)
			found[r.Key] = title
		}
	}
	return found
}

func indexedTitleServer(t *testing.T) (*Server, *delayedTitleReader) {
	t.Helper()
	d := &delayedTitleReader{batches: make(chan []driver.TitleRequest, 1), release: make(chan struct{})}
	return titleTestServer(t, d), d
}

func titleTestServer(t *testing.T, d driver.Driver) *Server {
	t.Helper()
	reg, err := driver.NewRegistry(driver.Instance{ID: "main", Kind: "fake", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	s := &Server{ctx: ctx, cancel: cancel, index: idx, backends: reg, scanner: catalog.NewScanner(reg, idx, nil), peers: map[*peer]bool{}}
	s.startIndexedTitles()
	t.Cleanup(func() {
		cancel()
		s.wg.Wait()
		idx.Close()
	})
	return s
}

func TestIndexedTitlesSharedColdSearch(t *testing.T) {
	s, d := indexedTitleServer(t)
	var failed driver.NativeKey
	for _, id := range []string{"success", "failed"} {
		key := driver.NativeKey{Kind: "fake", Namespace: "test", ID: id}
		_, _, err := s.index.Observe(s.ctx, "main", driver.Metadata{Key: key, CWD: "/project"})
		require.NoError(t, err)
		failed = key
	}
	connect := func() *peer {
		ctx, cancel := context.WithCancel(s.ctx)
		p := &peer{ctx: ctx, cancel: cancel, out: make(chan outgoing, 4)}
		s.peers[p] = true
		return p
	}
	a, b := connect(), connect()
	list := func(p *peer, v proto.SessionsListParams) proto.SessionsListResult {
		t.Helper()
		result := make(chan proto.SessionsListResult, 1)
		go func() {
			r, err := s.sessions(p, proto.Frame{Method: proto.MethodSessionsList, Params: marshal(v)})
			if err != nil {
				t.Error(err)
				result <- proto.SessionsListResult{}
				return
			}
			result <- r.(proto.SessionsListResult)
		}()
		return waitIndexedTitle(t, result, 2*time.Second, "list waited for a native read")
	}
	page := proto.SessionsListParams{Indexed: true}
	first := list(a, page)
	require.That(t, first.Total == 2 && first.TitlesPending && first.Sessions[0].FirstMessage == "", first)
	req := waitIndexedTitle(t, d.batches, time.Second, "no background read")
	require.That(t, len(req) == 2, req)
	a.cancel() // the read belongs to the daemon, not the first client
	search := proto.SessionsListParams{Query: "background"}
	cold := list(b, search)
	require.That(t, cold.Total == 0 && cold.TitlesPending, cold)
	close(d.release)
	msg := waitIndexedTitle(t, b.out, 3*time.Second, "no title completion notification")
	var f proto.Frame
	require.NoError(t, json.Unmarshal(msg.data, &f))
	require.That(t, f.Event == proto.EventSessionsChanged, f)
	for range 3 {
		ready := list(b, search)
		require.That(t, ready.Total == 1 && !ready.TitlesPending && ready.Sessions[0].NativeID == "success", ready)
	}
	require.That(t, len(d.batches) == 0, "duplicate read or immediate retry of failed lookup")
	changed, err := s.index.NoteActivity(s.ctx, failed, time.Now().Add(time.Hour).UnixMilli())
	require.NoError(t, err)
	require.That(t, changed && list(b, page).TitlesPending, "new version suppressed by negative cache")
	req = waitIndexedTitle(t, d.batches, time.Second, "version change did not retry")
	require.That(t, len(req) == 1 && req[0].Key == failed, req)
}

func TestIndexedTitlesBurstLimitAndShutdown(t *testing.T) {
	s, d := indexedTitleServer(t)
	req := []driver.TitleRequest{{Key: driver.NativeKey{ID: "last"}}, {Key: driver.NativeKey{ID: "over"}}}
	s.titles.mu.Lock()
	s.titles.searched["main"] = titleSearchBudget - 1
	s.titles.mu.Unlock()
	noop := func(int, driver.Title) {}
	pending := s.fillIndexedTitles("main", req, true, noop)
	require.That(t, pending, "missing last search job")
	batch := waitIndexedTitle(t, d.batches, time.Second, "no background read")
	require.That(t, len(batch) == 1 && batch[0] == req[0], batch)
	pending = s.fillIndexedTitles("main", req[1:], true, noop)
	require.That(t, !pending, "search would loop on eviction")
	pending = s.fillIndexedTitles("main", req[1:], false, noop)
	require.That(t, pending, "search budget blocked visible page")
	s.cancel() // reader is still waiting on d.release
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		close(d.release)
		t.Fatal("shutdown did not cancel native title read")
	}
	require.That(t, len(d.batches) == 0, "drained queued reads after shutdown")
}

func TestIndexedTitlesLargeSearchBatches(t *testing.T) {
	s, d := indexedTitleServer(t)
	requests := make([]driver.TitleRequest, 6000)
	for i := range requests {
		requests[i].Key.ID = fmt.Sprint(i)
	}
	for range 2 {
		for i := 0; i < len(requests); i += 1000 {
			pending := s.fillIndexedTitles("main", requests[i:i+1000], true, func(int, driver.Title) {})
			require.That(t, pending, i)
		}
	}
	close(d.release)
	deadline := time.After(5 * time.Second)
	seen := make(map[driver.NativeKey]bool)
	for len(seen) < len(requests) {
		select {
		case batch := <-d.batches:
			require.That(t, len(batch) <= 20, len(batch))
			for _, req := range batch {
				require.That(t, !seen[req.Key], "duplicate read", req)
				seen[req.Key] = true
			}
		case <-deadline:
			t.Fatal("incomplete batches", len(seen))
		}
	}
	for {
		found := 0
		pending := s.fillIndexedTitles("main", requests, true, func(int, driver.Title) { found++ })
		if !pending {
			require.That(t, found == len(requests) && len(d.batches) == 0, found)
			break
		}
		select {
		case <-deadline:
			t.Fatal("titles never settled")
		case <-time.After(time.Millisecond):
		}
	}
}

type staticTitleReader struct {
	driver.Driver
	source string
	calls  atomic.Int32
}

func (r *staticTitleReader) Namespace() string { return r.source }

func (r *staticTitleReader) ReadTitles(_ context.Context, page []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	r.calls.Add(1)
	found := make(map[driver.NativeKey]driver.Title, len(page))
	for _, req := range page {
		found[req.Key] = driver.Title{FirstMessage: fmt.Sprintf("title:%s:%s", r.source, req.Key.ID)}
	}
	return found
}

func TestFillSummaryTitlesGroupsBySourceWithAlias(t *testing.T) {
	a, b := &staticTitleReader{source: "a"}, &staticTitleReader{source: "b"}
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "a", Kind: "fake", Driver: a, Health: driver.Ready},
		driver.Instance{ID: "b", Kind: "fake", Driver: b, Health: driver.Ready},
	)
	require.NoError(t, err)
	s := &Server{backends: reg}
	rows := []proto.SessionSummary{
		{LogicalID: "1", Source: "a", NativeID: "n1", Availability: "available"},
		{LogicalID: "2", Source: "b", NativeID: "n2", Availability: "available", IndexName: "manual"},
		{LogicalID: "3", Source: "a", NativeID: "n3", Availability: "missing"},
		{LogicalID: "4", Source: "a", NativeID: "n4", Availability: "available"},
	}
	refs := []catalog.NativeRef{
		{Instance: "a", Key: driver.NativeKey{Kind: "fake", Namespace: "a", ID: "n1"}, Availability: "available"},
		{Instance: "b", Key: driver.NativeKey{Kind: "fake", Namespace: "b", ID: "n2"}, Availability: "available"},
		{Instance: "a", Key: driver.NativeKey{Kind: "fake", Namespace: "a", ID: "n3"}, Availability: "missing"},
		{Instance: "a", Key: driver.NativeKey{Kind: "fake", Namespace: "a", ID: "n4"}, Availability: "available"},
	}
	require.That(t, !s.fillSummaryTitles(t.Context(), rows, refs, false, false))
	require.That(t, a.calls.Load() == 1 && b.calls.Load() == 1, a.calls.Load(), b.calls.Load())
	require.That(t, rows[0].FirstMessage == "title:a:n1" && rows[1].IndexName == "manual" && rows[1].Title == "manual" && rows[1].FirstMessage == "title:b:n2" && rows[2].FirstMessage == "" && rows[3].FirstMessage == "title:a:n4", rows)
}
