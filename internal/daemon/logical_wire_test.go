//go:build linux

package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	"github.com/yaocccc/mogu/internal/require"
)

func enableLogical(w *wire) {
	w.t.Helper()
	d := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(w.t, slices.Contains(d.Features, proto.FeatureLogicalSessions) && slices.Contains(d.Features, proto.FeatureModelRoutes), "incorrect advertised features", d.Features)
	enabled := callResult[proto.ClientFeatures](w, proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, "unknown"}})
	require.That(w.t, slices.Equal(enabled.Features, []string{proto.FeatureLogicalSessions}), enabled)
}

func (f fixture) connectLogicalPair(t *testing.T) (*wire, *wire) {
	t.Helper()
	legacy, logical := f.connect(t), f.connect(t)
	enableLogical(logical)
	return legacy, logical
}

func startLogicalWire(t *testing.T, cfg daemon.Config) (fixture, func()) {
	t.Helper()
	f, srv := fixture{}.listen(t, cfg)
	return f, func() {
		srv.Close()
		if err := f.s.Close(); err != nil {
			t.Error(err)
		}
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
		require.NoError(t, os.MkdirAll(p, 0700))
	}
	bin := fixtureScript(t, fakeRPCScript)
	pd, err := pi.New(pi.Config{AgentDir: agent, Bin: bin})
	require.NoError(t, err)
	file := filepath.Join(agent, "sessions", "proj", "other-pi.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf("{\"type\":\"session\",\"id\":\"native\",\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"demo\"}}\n", cwd)), 0600))
	pg, err := pd.Discover(ctx, "")
	require.Thatf(t, err == nil && len(pg.Entries) == 1, "Pi fixture: %v %v", pg, err)
	fk := drivertest.New(drivertest.Config{PageSize: 1})
	walk := &gatedDiscovery{Fake: fk, waiting: make(chan struct{}), resume: make(chan struct{}), reading: make(chan struct{}), finishRead: make(chan struct{})}
	reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: pd, Health: driver.Ready}, driver.Instance{ID: "other", Kind: "fake", Driver: walk, Health: driver.Ready})
	require.NoError(t, err)
	// A Pi history owned by a different instance is not a legacy file alias.
	index, err := catalog.Open(state)
	require.NoError(t, err)
	owner, _, err := index.Observe(ctx, "other-pi", pg.Entries[0])
	require.NoError(t, err)
	alias, _, err := index.Observe(ctx, "pi", pg.Entries[0])
	require.That(t, err == nil && alias.ID == owner.ID, alias, err)
	var known catalog.Logical
	want := []string{owner.ID}
	for n := range 4 {
		id := fmt.Sprintf("n%d", n)
		key := fk.Seed(id, cwd, "m", []driver.Record{{ID: "m", Role: "user", Text: id}})
		m := driver.Metadata{Key: key, CWD: cwd}
		if n < 3 {
			known, _, err = index.Observe(ctx, "other", m)
			require.NoError(t, err)
			want = append(want, known.ID)
		}
	}
	require.NoError(t, index.Close())
	start := func() (*wire, *wire, func()) {
		f, closeServer := startLogicalWire(t, daemon.Config{Token: "secret", StateDir: state, Cwd: cwd, AgentDir: agent, Pi: bin, Backends: reg, NoPlanUsage: true})
		a, b := f.connect(t), f.connect(t)
		return a, b, func() {
			a.c.CloseNow()
			b.c.CloseNow()
			closeServer()
		}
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
	ls := callResult[proto.SessionsListResult](b, proto.MethodSessionsList, nil)
	require.That(t, len(ls.Sessions) == 0, "non-default Pi file leaked", ls)
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: file})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: file, Force: true})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: file, Name: "oops"})
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: known.ID})
	a.fails(proto.CodeBadRequest, proto.MethodSessionOpen, proto.SessionOpenParams{File: file, LogicalID: owner.ID})
	ls = callResult[proto.SessionsListResult](a, proto.MethodSessionsList, nil)
	require.That(t, len(ls.Sessions) == 4, "scanner published undiscovered member", ls)
	close(walk.resume)
	var last proto.SessionSummary
	for last.LogicalID == "" {
		updated := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, nil)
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
	ls = callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Cwd: cwd, Limit: 2})
	require.That(t, len(ls.Sessions) == 2 && ls.Next != "" && len(ls.Discovery) == 2, ls)
	tail := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Cwd: cwd, Limit: 2, Cursor: ls.Next})
	require.That(t, len(tail.Sessions) == 2 && tail.Next != "", tail)
	end := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Cwd: cwd, Limit: 2, Cursor: tail.Next})
	require.That(t, len(end.Sessions) == 1 && end.Next == "", end)
	want = append(want, last.LogicalID)
	slices.Sort(want)
	var listed []string
	for _, page := range []proto.SessionsListResult{ls, tail, end} {
		for _, r := range page.Sessions {
			listed = append(listed, r.LogicalID)
		}
	}
	slices.Sort(listed)
	require.That(t, slices.Equal(listed, want), listed, want)
	dirs := callResult[proto.DirsResult](a, proto.MethodSessionsDirs, nil)
	require.That(t, slices.Equal(dirs.Dirs, []string{cwd}), dirs)
	var x, y proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: owner.ID}, &x)
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: file}, &y)
	require.That(t, x.Session.Session == y.Session.Session && x.Session.File == "" && x.Session.LogicalID == owner.ID && x.Session.Availability == "available", x, y)
	b.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: x.Session.Session, Text: "no"})
	b.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: x.Session.Session})
	enableLogical(b)
	op := proto.SessionOpenParams{LogicalID: last.LogicalID}
	// A transiently unreadable history must not become a permanent empty
	// projection: a later explicit open retries after the source is repaired.
	fk.Seed("n3", cwd, "absent", nil)
	a.call(proto.MethodSessionOpen, op, &x)
	require.That(t, x.Session.Availability == "history_unavailable", x)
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
	a.mustWait(i, &x)
	b.mustWait(j, &y)
	require.That(t, y.Session.Session == x.Session.Session && x.Session.File == "" && x.Session.Source == "other", x, y)
	snap := a.snapshot(x.Session.Session)
	// Available history with no route chosen yet is not read-only: choosing a
	// route is how it becomes writable.
	require.That(t, len(snap.Items) == 1 && snap.Items[0].Text == "n3" && !snap.Meta.ReadOnly && snap.Meta.Title == "n3" && snap.Meta.Cwd == cwd, snap)
	b.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: x.Session.Session}, nil)
	after := a.snapshot(x.Session.Session)
	require.That(t, after.Meta.LogicalID == last.LogicalID && len(after.Items) == 1,
		"closing a writer-less reader evicted another peer's subscription", after)
	n := fk.Counts().HistoryReads
	require.That(t, n == 2, "concurrent opens read history", n)
	live := callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil)
	require.That(t, len(live.Sessions) == 0, live)
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: last.LogicalID, Name: "local alias"}, nil)
	a.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: last.LogicalID}, nil)
	ls = callResult[proto.SessionsListResult](b, proto.MethodSessionsList, proto.SessionsListParams{Hidden: true})
	require.That(t, len(ls.Sessions) == 1 && ls.Sessions[0].Name == "local alias", ls)
	stop()
	stop = nil
	a, b, stop = start()
	enableLogical(a)
	a.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: last.LogicalID}, nil)
	all := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, nil)
	var restarted []string
	for _, row := range all.Sessions {
		restarted = append(restarted, row.LogicalID)
	}
	slices.Sort(restarted)
	require.Thatf(t, slices.Equal(restarted, want), "IDs after restart: %v, want %v", restarted, want)
	a.call(proto.MethodSessionOpen, op, &y)
	require.That(t, y.Session.Session != x.Session.Session && y.Session.LogicalID == last.LogicalID && y.Session.Name == "local alias", y)
	// The previous subscription cannot authorize reads once the native CWD changes.
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: known.ID}, &y)
	prior := y.Session.Session
	s := a.snapshot(prior)
	require.That(t, len(s.Items) == 1, s)
	discoveryWait(t, a, func(l proto.SessionsListResult) bool { return discoveryStatus(l, "other").Complete })
	writer, err := catalog.Open(state)
	require.NoError(t, err)
	m, err := writer.CurrentMember(ctx, known.ID)
	require.NoError(t, err)
	updated, changed, err := writer.Observe(ctx, m.Instance, driver.Metadata{Key: m.Key, CWD: root})
	require.That(t, err == nil && changed && updated.ID == known.ID, updated, err)
	require.NoError(t, writer.Close())
	require.NoError(t, err)
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: prior})
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: known.ID}, &y)
	require.That(t, y.Session.Availability == "cwd_changed" && y.Session.Source == "other" && y.Session.Session != prior, y)
	b.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: y.Session.Session})
	c := fk.Counts()
	require.That(t, c.Opened == 0 && c.Created == 0 && c.NativeSends == 0, c)
	_, err = os.Stat(file)
	require.NoError(t, err)
	stop()
	stop = nil
	// Metadata survives an unavailable adapter. A stale single native row
	// does not authorize a read call on a missing driver, or fallback to Pi.
	reg, err = driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: pd, Health: driver.Ready}, driver.Instance{ID: "other", Kind: "fake", Health: driver.Unavailable})
	require.NoError(t, err)
	a, b, stop = start()
	enableLogical(a)
	a.call(proto.MethodSessionOpen, op, &y)
	require.That(t, y.Session.Availability == "unavailable" && y.Session.File == "" && y.Session.Name == "local alias", y)
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: y.Session.Session})
	// Different spelling of the very same inode must not grant permission to
	// write or delete the other instance's Pi history.
	aliasPath := filepath.Join(filepath.Dir(file), "alias.jsonl")
	require.NoError(t, os.Link(file, aliasPath))
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: aliasPath})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: aliasPath, Name: "forbidden"})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: aliasPath, Force: true})
}

func TestLogicalDiscoveryFencesLegacySubscriber(t *testing.T) {
	f := setup(t, 0)
	legacy, logical := f.connectLogicalPair(t)
	i := legacy.create()
	legacy.snapshot(i.Session)
	o := callResult[proto.SessionOpened](logical, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	logical.snapshot(i.Session)
	logical.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: o.Session.LogicalID}, nil)
	// Force a discovery change even if the writer's own metadata was already scanned.
	writeColdPiTitle(t, f, "sibling", "another prompt", "")
	logical.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	closed := readWireEvent[proto.SessionClosed](legacy, proto.EventSessionClosed)
	require.That(t, closed.Session == i.Session && closed.Reason == "logical_session_required" && len(liveList(legacy)) == 0, closed)
	require.That(t, len(liveList(logical)) == 1 && !hasEvent(logical.events, proto.EventSessionClosed), "negotiated subscriber detached")
}

func TestMultiBackendLogicalPiSourceAndProject(t *testing.T) {
	f := setup(t, 0)
	legacy, logical := f.connectLogicalPair(t)
	i := legacy.create() // sandbox fake RPC writes the fixture's first turn
	open := callResult[proto.SessionOpened](logical, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	id := open.Session.LogicalID
	require.That(t, id != "" && open.Session.Source == "pi" && open.Session.Session == i.Session, "did not adopt live Pi handle", open)
	ref := proto.SessionRef{Session: i.Session}
	logical.snapshot(i.Session)
	live := callResult[proto.SessionsLive](logical, proto.MethodSessionsLive, nil)
	require.That(t, len(live.Sessions) == 1 && live.Sessions[0].LogicalID == id && live.Sessions[0].Source == "pi", live)
	legacy.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "Native title"}, nil)
	logical.call(proto.MethodProjectsAdd, proto.ProjectAddParams{Cwd: f.root, Name: "Project alias"}, nil)
	manual := callResult[proto.ProjectsResult](logical, proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: proto.ProjectRef{Cwd: f.root, Name: "Project alias"}, Pinned: true})
	legacy.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	for _, w := range []*wire{logical, legacy} {
		empty := callResult[proto.SessionsLive](w, proto.MethodSessionsLive, nil)
		require.That(t, len(empty.Sessions) == 0, empty)
	}
	s := logical.snapshot(ref.Session)
	require.That(t, s.Meta.Phase == proto.PhaseCold && s.Meta.Name == "Native title" && s.Meta.Source == "pi" && s.Meta.LogicalID == id && s.Meta.Cwd == f.root,
		s.Meta)
	ls := callResult[proto.SessionsListResult](logical, proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root, Refresh: true})
	require.That(t, len(ls.Sessions) == 1 && ls.Sessions[0].LogicalID == id && ls.Sessions[0].Session == "" && ls.Sessions[0].Name == "Native title", ls)
	dirs := callResult[proto.DirsResult](logical, proto.MethodSessionsDirs, nil)
	after := callResult[proto.ProjectsResult](logical, proto.MethodProjectsList, nil)
	require.That(t, slices.Equal(dirs.Dirs, []string{f.root}) && slices.Equal(after.Projects, manual.Projects), dirs, after, manual)
	// Simulate external metadata drift with the writer already stopped: the
	// same native ID and inode must not authorize resuming in another CWD.
	raw, err := os.ReadFile(i.File)
	require.NoError(t, err)
	line, entries, ok := bytes.Cut(raw, []byte{'\n'})
	var header map[string]any
	require.That(t, ok && json.Unmarshal(line, &header) == nil, "missing sandbox header")
	other := filepath.Join(f.root, "other")
	require.NoError(t, os.Mkdir(other, 0700))
	header["cwd"] = other
	line, err = json.Marshal(header)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(i.File, append(append(line, '\n'), entries...), 0600))
	before := starts(t, f.root)
	logical.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	logical.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id})
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionModels, ref)
	require.That(t, before == starts(t, f.root), "project drift started a writer")
}
