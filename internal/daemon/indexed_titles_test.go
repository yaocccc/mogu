package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type titleProbeCounter struct {
	driver.Driver
	root  string
	calls int
}

func (d *titleProbeCounter) DiscoveryNamespace() string {
	d.calls++
	return d.root
}
func (d *titleProbeCounter) ProbeMetadata(context.Context, driver.NativeKey) error {
	return driver.ErrNotFound
}

func TestIndexedTitleChangeDoesNotProbeLiveHandles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &titleProbeCounter{}
		reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: d, Health: driver.Ready})
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		current := &peer{ctx: ctx, out: make(chan outgoing, 2)}
		current.logical.Store(true)
		legacy := &peer{ctx: ctx, out: make(chan outgoing, 2)}
		s := &Server{ctx: ctx, backends: reg, peers: map[*peer]bool{current: true, legacy: true},
			handles: map[string]*handle{"active": {file: "test.jsonl"}}, live: []proto.SessionInfo{{Session: "active"}}}
		s.titles.changed = make(chan struct{}, 1)
		go s.notifyIndexedTitles()
		s.titles.changed <- struct{}{}
		select {
		case msg := <-current.out:
			var f proto.Frame
			require.NoError(t, json.Unmarshal(msg.data, &f))
			require.That(t, f.Event == proto.EventSessionsChanged && len(legacy.out) == 0, "incorrect subscriber scope")
		case <-time.After(time.Second):
			t.Fatal("missing completion notification")
		}
		require.That(t, d.calls == 0, "title-only refresh inspected live handles", d.calls)
		s.discoveryChanged()
		require.That(t, d.calls == 1 && len(current.out) == 1 && len(legacy.out) == 0, "native discovery must still reconcile")
	})
}

type delayedTitleReader struct {
	driver.Driver
	cache   driver.TitleCache
	batches chan []driver.TitleRequest
	release chan struct{}
}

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
	idx, err := catalog.Open("")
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
		p.logical.Store(true)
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
		select {
		case r := <-result:
			return r
		case <-time.After(2 * time.Second):
			t.Fatal("list waited for a native read")
			return proto.SessionsListResult{}
		}
	}
	page := proto.SessionsListParams{Indexed: true}
	first := list(a, page)
	require.That(t, first.Total == 2 && first.TitlesPending && first.Sessions[0].FirstMessage == "", first)
	select {
	case req := <-d.batches:
		require.That(t, len(req) == 2, req)
	case <-time.After(time.Second):
		t.Fatal("no background read")
	}
	a.cancel() // the read belongs to the daemon, not the first client
	search := proto.SessionsListParams{Query: "background"}
	cold := list(b, search)
	require.That(t, cold.Total == 0 && cold.TitlesPending, cold)
	close(d.release)
	select {
	case msg := <-b.out:
		var f proto.Frame
		require.NoError(t, json.Unmarshal(msg.data, &f))
		require.That(t, f.Event == proto.EventSessionsChanged, f)
	case <-time.After(3 * time.Second):
		t.Fatal("no title completion notification")
	}
	for range 3 {
		ready := list(b, search)
		require.That(t, ready.Total == 1 && !ready.TitlesPending && ready.Sessions[0].NativeID == "success", ready)
	}
	require.That(t, len(d.batches) == 0, "duplicate read or immediate retry of failed lookup")
	changed, err := s.index.NoteActivity(s.ctx, failed, time.Now().Add(time.Hour).UnixMilli())
	require.NoError(t, err)
	require.That(t, changed && list(b, page).TitlesPending, "new version suppressed by negative cache")
	select {
	case req := <-d.batches:
		require.That(t, len(req) == 1 && req[0].Key == failed, req)
	case <-time.After(time.Second):
		t.Fatal("version change did not retry")
	}
}

func TestIndexedTitlesBurstLimitAndShutdown(t *testing.T) {
	s, d := indexedTitleServer(t)
	req := []driver.TitleRequest{{Key: driver.NativeKey{ID: "last"}}, {Key: driver.NativeKey{ID: "over"}}}
	s.titles.mu.Lock()
	s.titles.searched["main"] = titleSearchBudget - 1
	s.titles.mu.Unlock()
	_, pending := s.indexedTitles("main", req, true)
	require.That(t, pending, "missing last search job")
	select {
	case batch := <-d.batches:
		require.That(t, len(batch) == 1 && batch[0] == req[0], batch)
	case <-time.After(time.Second):
		t.Fatal("no background read")
	}
	_, pending = s.indexedTitles("main", req[1:], true)
	require.That(t, !pending, "search would loop on eviction")
	_, pending = s.indexedTitles("main", req[1:], false)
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
			_, pending := s.indexedTitles("main", requests[i:i+1000], true)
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
		found, pending := s.indexedTitles("main", requests, true)
		if !pending {
			require.That(t, len(found) == len(requests) && len(d.batches) == 0, len(found))
			break
		}
		select {
		case <-deadline:
			t.Fatal("titles never settled")
		case <-time.After(time.Millisecond):
		}
	}
}
