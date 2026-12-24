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
	s.update(h, proto.SessionInfo{Session: h.id, LogicalID: h.logicalID, File: h.file, Phase: h.phase})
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
	return s, d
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

func TestFillSummaryTitlesCapacityAndReuse(t *testing.T) {
	const pageSize = 2000

	newServer := func(sources int) (*Server, []*staticTitleReader) {
		t.Helper()
		instances := make([]driver.Instance, sources)
		readers := make([]*staticTitleReader, sources)
		for i := range sources {
			id := fmt.Sprintf("src-%02d", i)
			readers[i] = &staticTitleReader{source: id}
			instances[i] = driver.Instance{ID: id, Kind: "fake", Driver: readers[i], Health: driver.Ready}
		}
		reg, err := driver.NewRegistry(instances...)
		require.NoError(t, err)
		return &Server{backends: reg}, readers
	}

	makeRows := func(n, sources int, prefix string) ([]proto.SessionSummary, []catalog.NativeRef) {
		rows := make([]proto.SessionSummary, n)
		refs := make([]catalog.NativeRef, n)
		for i := range n {
			src := fmt.Sprintf("src-%02d", i%sources)
			nativeID := fmt.Sprintf("%s-%04d", prefix, i)
			rows[i] = proto.SessionSummary{
				LogicalID:    fmt.Sprintf("logical-%s-%04d", prefix, i),
				Source:       src,
				NativeID:     nativeID,
				Availability: "available",
				Cwd:          "/project",
				Modified:     int64(i + 1),
			}
			refs[i] = catalog.NativeRef{
				Instance:     src,
				Key:          driver.NativeKey{Kind: "fake", Namespace: src, ID: nativeID},
				Availability: "available",
			}
		}
		return rows, refs
	}

	totalCap := func(sc *summaryTitleScratch) (reqCap, idxCap int) {
		for id, reqs := range sc.reqs {
			reqCap += cap(reqs)
			idxCap += cap(sc.idxs[id])
		}
		return reqCap, idxCap
	}

	for _, sources := range []int{1, 8, 64} {
		t.Run(fmt.Sprintf("sources_%d", sources), func(t *testing.T) {
			s, _ := newServer(sources)
			rows, refs := makeRows(pageSize, sources, "page")
			var scratch summaryTitleScratch
			pending := s.fillSummaryTitles(t.Context(), &scratch, rows, refs, false, false)
			require.That(t, !pending)

			reqCap, idxCap := totalCap(&scratch)
			// Capacity must stay proportional to the actual request count rather
			// than scaling as O(rows * sources) across interleaved instances.
			require.That(t, reqCap <= 2*pageSize, "reserved request capacity too large", sources, reqCap)
			require.That(t, idxCap <= 2*pageSize, "reserved index capacity too large", sources, idxCap)

			for i, row := range rows {
				want := fmt.Sprintf("title:%s:page-%04d", row.Source, i)
				require.That(t, row.FirstMessage == want, i, row.FirstMessage, want)
			}
		})
	}

	t.Run("search_batch_reuse", func(t *testing.T) {
		s, readers := newServer(4)
		var scratch summaryTitleScratch

		// Batch 1 touches all 4 sources (25 requests each).
		rows1, refs1 := makeRows(100, 4, "b1")
		require.That(t, !s.fillSummaryTitles(t.Context(), &scratch, rows1, refs1, false, true))
		for i, row := range rows1 {
			require.That(t, row.FirstMessage == fmt.Sprintf("title:%s:b1-%04d", row.Source, i), i, row.FirstMessage)
		}
		capSrc0 := cap(scratch.reqs["src-00"])
		capSrc1 := cap(scratch.reqs["src-01"])
		for i, r := range readers {
			require.That(t, r.calls.Load() == 1, i, r.calls.Load())
		}

		// Batch 2 touches only src-00 and src-01 (15 unnamed rows each, plus pre-named rows).
		rows2, refs2 := makeRows(40, 2, "b2")
		for i := 0; i < 10; i++ {
			rows2[i].Name = fmt.Sprintf("manual-%d", i)
		}
		require.That(t, !s.fillSummaryTitles(t.Context(), &scratch, rows2, refs2, false, true))

		// Scratch slices are reused without growing backing arrays, and unused
		// sources from batch 1 are not queried again.
		require.That(t, cap(scratch.reqs["src-00"]) == capSrc0 && cap(scratch.reqs["src-01"]) == capSrc1,
			cap(scratch.reqs["src-00"]), capSrc0, cap(scratch.reqs["src-01"]), capSrc1)
		require.That(t, readers[0].calls.Load() == 2 && readers[1].calls.Load() == 2, readers[0].calls.Load(), readers[1].calls.Load())
		require.That(t, readers[2].calls.Load() == 1 && readers[3].calls.Load() == 1, readers[2].calls.Load(), readers[3].calls.Load())

		for i, row := range rows2 {
			if i < 10 {
				require.That(t, row.Name == fmt.Sprintf("manual-%d", i) && row.FirstMessage == "", i, row)
			} else {
				require.That(t, row.FirstMessage == fmt.Sprintf("title:%s:b2-%04d", row.Source, i), i, row.FirstMessage)
			}
		}
	})
}
