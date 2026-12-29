package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// No CachedTitleReader: listing must never fall back to a synchronous read.
type listTitleReader struct {
	driver.Driver
	reads int
}

func (*listTitleReader) Namespace() string { return "test" }

func (d *listTitleReader) ReadTitles(context.Context, []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	d.reads++
	return nil
}

// Titles are verified before timing, so a list or search reads only SQLite
// and memory. ReadTitles would mean a native read on the request path.
type benchTitleReader struct {
	driver.Driver
	cache driver.TitleCache
	reads atomic.Int32
}

func (*benchTitleReader) Namespace() string { return "test" }

func (d *benchTitleReader) CachedTitle(r driver.TitleRequest) (driver.Title, bool) {
	return d.cache.Cached(r)
}

func (d *benchTitleReader) ReadTitles(context.Context, []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	d.reads.Add(1)
	return nil
}

func BenchmarkIndexedSessionList(b *testing.B) {
	const n = 600
	idx, err := catalog.Open("", backend.IndexFormat()) // private temporary state directory, removed on Close
	require.NoError(b, err)
	d := new(benchTitleReader)
	reg, err := driver.NewRegistry(driver.Instance{ID: "main", Kind: "fake", Driver: d, Health: driver.Ready})
	require.NoError(b, err)
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{ctx: ctx, cancel: cancel, index: idx, backends: reg, scanner: catalog.NewScanner(reg, idx, nil)}
	s.startIndexedTitles()
	b.Cleanup(func() {
		cancel()
		s.wg.Wait()
		idx.Close()
	})
	base := time.Now().Add(time.Hour).UnixMilli()
	for i := range n {
		key := driver.NativeKey{Kind: "fake", Namespace: "test", ID: fmt.Sprintf("item-%03d", i)}
		_, _, err := idx.Observe(ctx, "main", driver.Metadata{Key: key, CWD: "/project"})
		require.NoError(b, err)
		at := base + int64(i) // item-000 is oldest, beyond the first page
		changed, err := idx.NoteActivity(ctx, key, at)
		require.NoError(b, err)
		require.That(b, changed, key)
		msg := "ordinary prompt " + key.ID
		if i == 0 {
			msg = "needle prompt"
		}
		req := driver.TitleRequest{Key: key, CWD: "/project", Modified: at}
		d.cache.Put(req, at, 0, driver.Title{FirstMessage: msg})
	}
	check := func(b *testing.B, v proto.SessionsListParams, total, size int) proto.SessionsListResult {
		r, err := s.logicalList(ctx, v)
		require.Thatf(b, err == nil && r.Total == total && len(r.Sessions) == size && !(r.TitlesPending), "err=%v total=%d len=%d pending=%t", err, r.Total, len(r.Sessions), r.TitlesPending)
		return r
	}
	b.Run("first-page", func(b *testing.B) {
		for b.Loop() {
			if r := check(b, proto.SessionsListParams{Indexed: true}, n, 20); r.Next == "" || r.Sessions[0].FirstMessage == "" {
				b.Fatal("missing cursor or cached title")
			}
		}
	})
	b.Run("search-off-first-page", func(b *testing.B) {
		for b.Loop() {
			if r := check(b, proto.SessionsListParams{Query: "NEEDLE"}, 1, 1); r.Sessions[0].NativeID != "item-000" {
				b.Fatal("wrong match", r.Sessions[0].NativeID)
			}
		}
	})
	if n := d.reads.Load(); n != 0 {
		b.Fatal("native title read on the request path", n)
	}
}

func TestIndexedSessionList(t *testing.T) {
	ctx := t.Context()
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	d := new(listTitleReader)
	reg, err := driver.NewRegistry(driver.Instance{ID: "main", Kind: "fake", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	s := &Server{ctx: ctx, index: idx, backends: reg, scanner: catalog.NewScanner(reg, idx, nil)}
	for i := range 23 {
		key := driver.NativeKey{Kind: "fake", Namespace: "test", ID: fmt.Sprintf("item-%02d", i)}
		_, _, err := idx.Observe(ctx, "main", driver.Metadata{Key: key, CWD: "/project"})
		require.NoError(t, err)
	}
	list := func(v proto.SessionsListParams) proto.SessionsListResult {
		t.Helper()
		r, err := s.logicalList(ctx, v)
		require.NoError(t, err)
		return r
	}
	first := list(proto.SessionsListParams{Indexed: true})
	require.That(t, len(first.Sessions) == 20 && first.Total == 23 && first.Next != "", first)
	last := list(proto.SessionsListParams{Indexed: true, Cursor: first.Next})
	require.That(t, len(last.Sessions) == 3 && last.Total == 23 && last.Next == "", last)
	source := list(proto.SessionsListParams{Source: "main"})
	more := list(proto.SessionsListParams{Source: "main", Cursor: source.Next})
	require.That(t, source.Total == 23 && len(source.Sessions) == 20 && len(more.Sessions) == 3 && more.Sessions[2] == last.Sessions[2], source, more)
	row := last.Sessions[2]
	require.NoError(t, idx.Rename(ctx, row.LogicalID, "Àlpha title"))
	for _, query := range []string{"  àLPHA  ", row.NativeID, row.LogicalID} {
		r := list(proto.SessionsListParams{Query: query, Source: "main"})
		require.That(t, r.Total == 1 && len(r.Sessions) == 1 && r.Sessions[0].LogicalID == row.LogicalID, r)
	}
	for _, v := range []proto.SessionsListParams{{Source: "MAIN"}, {Query: "unknown"}, {Indexed: true, Cwd: "/other"}, {Indexed: true, Hidden: true}} {
		r := list(v)
		b, err := json.Marshal(r)
		require.NoError(t, err)
		require.That(t, r.Total == 0 && r.Next == "" && strings.Contains(string(b), `"total":0`) && strings.Contains(string(b), `"sessions":[]`), string(b))
	}
	p := proto.SessionsListParams{Query: "PROJECT", Source: "main", Limit: 2}
	one := list(p)
	require.That(t, one.Total == 23 && len(one.Sessions) == 2 && one.Next != "", one)
	p.Cursor = one.Next
	two := list(p)
	require.That(t, two.Total == 23 && two.Sessions[0].LogicalID == first.Sessions[2].LogicalID, two)
	changed := func(v proto.SessionsListParams) {
		t.Helper()
		_, err := s.logicalList(ctx, v)
		var e *proto.Error
		require.That(t, errors.As(err, &e) && e.Reason == "list_changed", err)
	}
	for _, mutate := range []func(*proto.SessionsListParams){
		func(q *proto.SessionsListParams) { q.Query = "item" },
		func(q *proto.SessionsListParams) { q.Source = "" },
		func(q *proto.SessionsListParams) { q.Cwd = "/project" },
		func(q *proto.SessionsListParams) { q.Limit++ },
	} {
		other := p
		mutate(&other)
		changed(other)
	}
	// A cached first message can change membership without advancing the list generation.
	a, b := first.Sessions[0], first.Sessions[1]
	s.byLogical = map[string]*handle{a.LogicalID: {listed: proto.SessionInfo{NativeID: a.NativeID, Source: "main", Title: "Àlpha one"}, listedFirstMessage: "Àlpha one"}}
	q := proto.SessionsListParams{Query: "àlpha", Limit: 1}
	matches := list(q)
	require.That(t, matches.Total == 2 && len(matches.Sessions) == 1 && matches.Sessions[0].LogicalID == a.LogicalID && matches.Next != "", matches)
	q.Cursor = matches.Next
	// The second match is the last catalog row, not the second row.
	tail := list(q)
	require.That(t, tail.Total == 2 && tail.Next == "" && len(tail.Sessions) == 1 &&
		tail.Sessions[0].LogicalID == row.LogicalID && tail.Sessions[0].NativeID == row.NativeID, tail)
	s.byLogical[b.LogicalID] = &handle{listed: proto.SessionInfo{NativeID: b.NativeID, Source: "main", Title: "Àlpha two"}, listedFirstMessage: "Àlpha two"}
	changed(q)
	ids := proto.SessionsListParams{Indexed: true, LogicalIDs: []string{row.LogicalID}}
	require.That(t, list(ids).Total == 1, "targeted list total")
	ids.Query = "x"
	_, err = s.logicalList(ctx, ids)
	var bad *proto.Error
	require.That(t, errors.As(err, &bad) && bad.Code == proto.CodeBadRequest, err)
	require.That(t, d.reads == 0, d.reads)
	legacy := list(proto.SessionsListParams{})
	require.That(t, d.reads == 1 && len(legacy.Sessions) == 23 && legacy.Total == 23, legacy, d.reads)
}

// Commit a write from the first batch's title lookup. Both SQLite transactions
// are live at this point, with no timing window for the test to miss.
type writingTitleReader struct {
	benchTitleReader
	writeOnce func()
}

func (d *writingTitleReader) CachedTitle(r driver.TitleRequest) (driver.Title, bool) {
	d.writeOnce()
	return d.cache.Cached(r)
}

func TestSearchListPageOneAtomicUnderConcurrentWrites(t *testing.T) {
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	idx, err := catalog.Open(state, backend.IndexFormat())
	require.NoError(t, err)
	require.NoError(t, idx.Close())

	// Seed the real schema offline. With zero activity, logical ID order
	// puts the only match just beyond the first 1000-row search batch.
	const boundary = 1000
	db, err := sql.Open("sqlite", filepath.Join(state, "sessions", "index.sqlite"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i<?),
		items(i,id) AS (SELECT i, printf('item-%04d',i) FROM n)
		INSERT INTO sessions(logical_id,raw_cwd,cwd,state,created,activity,native_key,driver,namespace,native_id,discriminator,instance,availability)
		SELECT printf('row-%04d',i),'/project','/project','visible',0,0,
			json_array('fake','test',id,''),'fake','test',id,'','main','available' FROM items`, boundary)
	require.NoError(t, db.Close())
	require.NoError(t, err)

	idx, err = catalog.Open(state, backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	d := new(writingTitleReader)
	reg, err := driver.NewRegistry(driver.Instance{ID: "main", Kind: "fake", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	s := &Server{ctx: ctx, index: idx, backends: reg, scanner: catalog.NewScanner(reg, idx, nil)}

	lastID := fmt.Sprintf("row-%04d", boundary)
	var last driver.TitleRequest
	for i := 0; i <= boundary; i++ {
		key := driver.NativeKey{Kind: "fake", Namespace: "test", ID: fmt.Sprintf("item-%04d", i)}
		last = driver.TitleRequest{Key: key, CWD: "/project"}
		d.cache.Put(last, 0, 0, driver.Title{FirstMessage: "ordinary prompt"})
	}
	d.cache.Put(last, 0, 0, driver.Title{FirstMessage: "needle prompt"})
	d.writeOnce = sync.OnceFunc(func() {
		// Move the match to the front of the *next* snapshot. A reader
		// re-opening between batches would lose it or return list_changed.
		changed, err := idx.NoteActivity(ctx, last.Key, 1)
		require.NoError(t, err)
		require.That(t, changed, "activity write did not commit")
	})

	r, err := s.logicalList(ctx, proto.SessionsListParams{Query: "needle", Limit: 10})
	require.NoError(t, err)
	require.That(t, r.Total == 1 && len(r.Sessions) == 1 && r.Sessions[0].NativeID == last.Key.ID &&
		r.Sessions[0].LogicalID == lastID && r.Sessions[0].Modified == 0 && !r.TitlesPending, r)
	current, err := idx.Resolve(ctx, last.Key)
	require.NoError(t, err)
	require.That(t, current.Activity == 1, "write did not overlap the read snapshot")
}
