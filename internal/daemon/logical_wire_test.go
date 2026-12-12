//go:build linux

package daemon_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
)

func enableLogical(w *wire) {
	w.t.Helper()
	var d proto.DaemonInfo
	w.call(proto.MethodDaemonInfo, nil, &d)
	if !slices.Contains(d.Features, proto.FeatureLogicalSessions) || !slices.Contains(d.Features, proto.FeatureModelRoutes) {
		w.t.Fatal("incorrect advertised features", d.Features)
	}
	var enabled proto.ClientFeatures
	w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, "unknown"}}, &enabled)
	if !slices.Equal(enabled.Features, []string{proto.FeatureLogicalSessions}) {
		w.t.Fatal(enabled)
	}
}

// Stop just before discovery returns the fifth native identity. Listing and
// opening known tasks on two connections must not wait for this page.
type gatedDiscovery struct {
	*drivertest.Fake
	once                sync.Once
	waiting, resume     chan struct{}
	reads               atomic.Int32
	reading, finishRead chan struct{}
}

func (g *gatedDiscovery) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	if cursor == "n2" {
		g.once.Do(func() { close(g.waiting) })
		select {
		case <-ctx.Done():
			return driver.Page{}, ctx.Err()
		case <-g.resume:
		}
	}
	return g.Fake.Discover(ctx, cursor)
}

func (g *gatedDiscovery) ReadHistory(ctx context.Context, key driver.NativeKey, span driver.Span) (driver.History, error) {
	if key.ID == "n3" && g.reads.Add(1) == 2 {
		close(g.reading)
		select {
		case <-ctx.Done():
			return driver.History{}, ctx.Err()
		case <-g.finishRead:
		}
	}
	return g.Fake.ReadHistory(ctx, key, span)
}

func TestMultiBackendLogicalWire(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	t.Setenv("HOME", root)
	cwd := filepath.Join(root, "work")
	agent := filepath.Join(root, "agent")
	state := filepath.Join(root, "state")
	for _, p := range []string{cwd, filepath.Join(agent, "sessions", "proj"), state} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	if err != nil {
		t.Fatal(err)
	}
	pd, err := pi.New(pi.Config{AgentDir: agent, Bin: bin})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(agent, "sessions", "proj", "mixed.jsonl")
	if err = os.WriteFile(file, []byte(fmt.Sprintf("{\"type\":\"session\",\"id\":\"native\",\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"demo\"}}\n", cwd)), 0600); err != nil {
		t.Fatal(err)
	}
	pg, err := pd.Discover(ctx, "")
	if err != nil || len(pg.Entries) != 1 {
		t.Fatalf("Pi fixture: %v %v", pg, err)
	}
	fk := drivertest.New(drivertest.Config{PageSize: 1})
	walk := &gatedDiscovery{Fake: fk, waiting: make(chan struct{}), resume: make(chan struct{}), reading: make(chan struct{}), finishRead: make(chan struct{})}
	reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: pd, Health: driver.Ready}, driver.Instance{ID: "other", Kind: "fake", Driver: walk, Health: driver.Ready})
	if err != nil {
		t.Fatal(err)
	}
	// Five native references, three owned by one task; scan must never split it.
	index, err := catalog.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	mixed, _, err := index.Observe(ctx, "pi", pg.Entries[0])
	if err != nil {
		t.Fatal(err)
	}
	var known catalog.Logical
	for n := range 4 {
		id := fmt.Sprintf("n%d", n)
		key := fk.Seed(id, cwd, "m", []driver.Record{{ID: "m", Role: "user", Text: id}})
		m := driver.Metadata{Key: key, CWD: cwd}
		if n < 2 {
			err = index.Claim(ctx, mixed.ID, "other", m)
		} else if n == 2 {
			known, _, err = index.Observe(ctx, "other", m)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = index.Close(); err != nil {
		t.Fatal(err)
	}
	start := func() (*wire, *wire, func()) {
		s, err := daemon.New(daemon.Config{Token: "secret", StateDir: state, Cwd: cwd, AgentDir: agent, Pi: bin, Backends: reg, NoPlanUsage: true})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(s.LocalHandler())
		f := fixture{s: s, url: "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath}
		a, b := f.connect(t), f.connect(t)
		stop := func() {
			a.c.CloseNow()
			b.c.CloseNow()
			srv.Close()
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}
		return a, b, stop
	}
	a, b, stop := start()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	enableLogical(a)
	select {
	case <-walk.waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("scanner did not request last page")
	}
	var ls proto.SessionsListResult
	b.call(proto.MethodSessionsList, nil, &ls)
	if len(ls.Sessions) != 0 {
		t.Fatal("mixed Pi file leaked", ls)
	}
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: file})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: file, Force: true})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: file, Name: "oops"})
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: known.ID})
	a.fails(proto.CodeBadRequest, proto.MethodSessionOpen, proto.SessionOpenParams{File: file, LogicalID: mixed.ID})
	ls = proto.SessionsListResult{}
	a.call(proto.MethodSessionsList, nil, &ls)
	if len(ls.Sessions) != 2 {
		t.Fatal("scanner published undiscovered member", ls)
	}
	close(walk.resume)
	var last proto.SessionSummary
	for last.LogicalID == "" {
		var updated proto.SessionsListResult
		a.call(proto.MethodSessionsList, nil, &updated)
		for _, r := range updated.Sessions {
			if r.NativeID == "n3" {
				last = r
			}
		}
		if last.LogicalID == "" {
			for !hasEvent(a.events, proto.EventSessionsChanged) {
				a.read()
			}
			a.events = nil
		}
	}
	ls = proto.SessionsListResult{}
	a.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cwd, Limit: 2}, &ls)
	if len(ls.Sessions) != 2 || ls.Next == "" || len(ls.Discovery) != 2 {
		t.Fatal(ls)
	}
	var tail proto.SessionsListResult
	a.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cwd, Limit: 2, Cursor: ls.Next}, &tail)
	if len(tail.Sessions) != 1 || tail.Next != "" || tail.Sessions[0].LogicalID == ls.Sessions[0].LogicalID || tail.Sessions[0].LogicalID == ls.Sessions[1].LogicalID {
		t.Fatal(tail)
	}
	var dirs proto.DirsResult
	a.call(proto.MethodSessionsDirs, nil, &dirs)
	if !slices.Equal(dirs.Dirs, []string{cwd}) {
		t.Fatal(dirs)
	}
	var x, y proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: mixed.ID}, &x)
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: file}, &y)
	if x.Session.Session != y.Session.Session || x.Session.File != "" || x.Session.Availability != "segments_unavailable" {
		t.Fatal(x, y)
	}
	b.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: x.Session.Session, Text: "no"})
	b.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: x.Session.Session})
	enableLogical(b)
	op := proto.SessionOpenParams{LogicalID: last.LogicalID}
	// A transiently unreadable history must not become a permanent empty
	// projection: a later explicit open retries after the source is repaired.
	fk.Seed("n3", cwd, "absent", nil)
	a.call(proto.MethodSessionOpen, op, &x)
	if x.Session.Availability != "history_unavailable" {
		t.Fatal(x)
	}
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: x.Session.Session})
	fk.Seed("n3", cwd, "m", []driver.Record{{ID: "m", Role: "user", Text: "n3"}})
	i := a.send(proto.MethodSessionOpen, op)
	select {
	case <-walk.reading:
	case <-time.After(5 * time.Second):
		t.Fatal("cold projection never retried")
	}
	j := b.send(proto.MethodSessionOpen, op)
	close(walk.finishRead)
	if e := a.wait(i, &x); e != nil {
		t.Fatal(e)
	}
	if e := b.wait(j, &y); e != nil {
		t.Fatal(e)
	}
	if y.Session.Session != x.Session.Session || x.Session.File != "" || x.Session.Source != "other" {
		t.Fatal(x, y)
	}
	snap := a.snapshot(x.Session.Session)
	// Available history with no route chosen yet is not read-only: choosing a
	// route is how it becomes writable.
	if len(snap.Items) != 1 || snap.Items[0].Text != "n3" || snap.Meta.ReadOnly || snap.Meta.Title != "n3" || snap.Meta.Cwd != cwd {
		t.Fatal(snap)
	}
	b.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: x.Session.Session}, nil)
	if after := a.snapshot(x.Session.Session); after.Meta.LogicalID != last.LogicalID || len(after.Items) != 1 {
		t.Fatal("closing a writer-less reader evicted another peer's subscription", after)
	}
	if n := fk.Counts().HistoryReads; n != 2 {
		t.Fatal("concurrent opens read history", n)
	}
	var live proto.SessionsLive
	a.call(proto.MethodSessionsLive, nil, &live)
	if len(live.Sessions) != 0 {
		t.Fatal(live)
	}
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: last.LogicalID, Name: "local alias"}, nil)
	a.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: last.LogicalID}, nil)
	ls = proto.SessionsListResult{}
	b.call(proto.MethodSessionsList, proto.SessionsListParams{Hidden: true}, &ls)
	if len(ls.Sessions) != 1 || ls.Sessions[0].Name != "local alias" {
		t.Fatal(ls)
	}
	stop()
	stop = nil
	a, b, stop = start()
	enableLogical(a)
	a.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: last.LogicalID}, nil)
	var all proto.SessionsListResult
	a.call(proto.MethodSessionsList, nil, &all)
	var restarted []string
	for _, row := range all.Sessions {
		restarted = append(restarted, row.LogicalID)
	}
	want := []string{mixed.ID, known.ID, last.LogicalID}
	slices.Sort(restarted)
	slices.Sort(want)
	if !slices.Equal(restarted, want) {
		t.Fatalf("IDs after restart: %v, want %v", restarted, want)
	}
	a.call(proto.MethodSessionOpen, op, &y)
	if y.Session.Session == x.Session.Session || y.Session.LogicalID != last.LogicalID || y.Session.Name != "local alias" {
		t.Fatal(y)
	}
	// A cached single-native reader is not a certificate of permanent
	// ownership. Simulate the index transaction that attaches a second
	// binding; the former view must not claim to be the complete transcript.
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: known.ID}, &y)
	prior := y.Session.Session
	if s := a.snapshot(prior); len(s.Items) != 1 {
		t.Fatal(s)
	}
	writer, err := catalog.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	key := fk.Seed("extra", cwd, "u", []driver.Record{{ID: "u", Role: "user", Text: "other native"}})
	err = writer.Claim(ctx, known.ID, "other", driver.Metadata{Key: key, CWD: cwd})
	if e := writer.Close(); e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatal(err)
	}
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: prior})
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: known.ID}, &y)
	if y.Session.Availability != "segments_unavailable" || y.Session.Source != "mixed" || y.Session.Session == prior {
		t.Fatal(y)
	}
	b.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: y.Session.Session})
	if c := fk.Counts(); c.Opened != 0 || c.Created != 0 || c.NativeSends != 0 {
		t.Fatal(c)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	stop()
	stop = nil
	// Metadata survives an unavailable adapter. A stale single native row
	// does not authorize a read call on a missing driver, or fallback to Pi.
	reg, err = driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: pd, Health: driver.Ready}, driver.Instance{ID: "other", Kind: "fake", Health: driver.Unavailable})
	if err != nil {
		t.Fatal(err)
	}
	a, b, stop = start()
	enableLogical(a)
	a.call(proto.MethodSessionOpen, op, &y)
	if y.Session.Availability != "unavailable" || y.Session.File != "" || y.Session.Name != "local alias" {
		t.Fatal(y)
	}
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: y.Session.Session})
	// Different spelling of the very same inode must not grant permission to
	// write or delete the Pi member of the mixed task.
	alias := filepath.Join(filepath.Dir(file), "alias.jsonl")
	if err := os.Link(file, alias); err != nil {
		t.Fatal(err)
	}
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: alias})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: alias, Name: "forbidden"})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: alias, Force: true})
}
