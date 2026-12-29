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
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func (f fixture) connectLogicalPair(t *testing.T) (*wire, *wire) {
	t.Helper()
	return f.connect(t), f.connect(t)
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
	writeTransferModels(t, agent, 200000)
	pd := newWirePi(t, agent, bin)
	file := filepath.Join(agent, "sessions", "proj", "other-pi.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf("{\"type\":\"session\",\"id\":\"native\",\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"demo\"}}\n", cwd)), 0600))
	pg, err := pd.Discover(ctx, "")
	require.Thatf(t, err == nil && len(pg.Entries) == 1, "Pi fixture: %v %v", pg, err)
	fk := drivertest.New(drivertest.Config{PageSize: 1})
	walk := &gatedDiscovery{Fake: fk, waiting: make(chan struct{}), resume: make(chan struct{}), reading: make(chan struct{}), finishRead: make(chan struct{})}
	reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: pd, Health: driver.Ready}, driver.Instance{ID: "other", Kind: "fake", Driver: walk, Health: driver.Ready})
	require.NoError(t, err)
	// A Pi history owned by a different instance is not a primary Pi file alias.
	index, err := catalog.Open(state, backend.IndexFormat())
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
		f, closeServer := startLogicalWire(t, daemon.Config{Token: "secret", StateDir: state, Cwd: cwd, Backends: reg, NoPlanUsage: true})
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
	select {
	case <-walk.waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("scanner did not request last page")
	}
	ls := discoveryList(b)
	ids := discoveryIDs(t, ls.Sessions)
	require.That(t, len(ids) == 4 && ids["native"] == owner.ID, ls)
	for _, row := range ls.Sessions {
		require.That(t, row.File == "", "non-default Pi file leaked", row)
	}
	b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: file, Force: true})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: file, Name: "oops"})
	a.fails(proto.CodeBadRequest, proto.MethodSessionOpen, proto.SessionOpenParams{File: file, LogicalID: owner.ID})
	ls = discoveryList(a)
	require.That(t, len(ls.Sessions) == 4, "scanner published undiscovered member", ls)
	for _, row := range ls.Sessions {
		require.That(t, ids[row.NativeID] == row.LogicalID && row.File == "", row, ids)
	}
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
	b.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: file}, &y)
	require.That(t, x.Session.Session == y.Session.Session && x.Session.File == "" && x.Session.LogicalID == owner.ID && x.Session.Availability == "available", x, y)
	// Resolving the alias grants a history view, not access to a direct Pi writer.
	shared := b.snapshot(y.Session.Session)
	require.That(t, shared.Meta.LogicalID == owner.ID && shared.Meta.ReadOnly && len(shared.Items) == 1 && shared.Items[0].Text == "demo", shared)
	preview := callResult[proto.ModelsPreviewResult](b, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	idx := slices.IndexFunc(preview.Routes, func(r proto.ModelRoute) bool { return r.Available && r.Model == "fixture-model" })
	require.That(t, idx >= 0, preview)
	input := localInput(shared.Meta, preview.Routes[idx].RouteID, "other-owner", "no")
	denied := b.wait(b.send(proto.MethodSessionSubmit, input), nil)
	require.That(t, denied != nil && denied.Code == proto.CodeUnavailable && denied.Reason == "history_unavailable", denied)
	errReply := b.wait(b.send(proto.MethodSessionCommands, proto.SessionRef{Session: y.Session.Session}), nil)
	require.That(t, errReply != nil && errReply.Code == proto.CodeUnavailable && errReply.Reason == "read_only", errReply)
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
	require.That(t, len(ls.Sessions) == 1 && ls.Sessions[0].IndexName == "local alias", ls)
	stop()
	stop = nil
	a, b, stop = start()
	a.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: last.LogicalID}, nil)
	all := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, nil)
	var restarted []string
	for _, row := range all.Sessions {
		restarted = append(restarted, row.LogicalID)
	}
	slices.Sort(restarted)
	require.Thatf(t, slices.Equal(restarted, want), "IDs after restart: %v, want %v", restarted, want)
	a.call(proto.MethodSessionOpen, op, &y)
	require.That(t, y.Session.Session != x.Session.Session && y.Session.LogicalID == last.LogicalID && y.Session.IndexName == "local alias", y)
	// The previous subscription cannot authorize reads once the native CWD changes.
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: known.ID}, &y)
	prior := y.Session.Session
	s := a.snapshot(prior)
	require.That(t, len(s.Items) == 1, s)
	discoveryWait(t, a, func(l proto.SessionsListResult) bool { return discoveryStatus(l, "other").Complete })
	writer, err := catalog.Open(state, backend.IndexFormat())
	require.NoError(t, err)
	m, err := writer.NativeRef(ctx, known.ID)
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
	a.call(proto.MethodSessionOpen, op, &y)
	require.That(t, y.Session.Availability == "unavailable" && y.Session.File == "" && y.Session.IndexName == "local alias", y)
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: y.Session.Session})
	// Different spelling of the very same inode must not grant permission to
	// write or delete the other instance's Pi history.
	aliasPath := filepath.Join(filepath.Dir(file), "alias.jsonl")
	require.NoError(t, os.Link(file, aliasPath))
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: aliasPath})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: aliasPath, Name: "forbidden"})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: aliasPath, Force: true})
}

func TestLogicalDiscoveryKeepsBothSubscribers(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connectLogicalPair(t)
	i := a.create()
	a.snapshot(i.Session)
	o := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	require.That(t, i.LogicalID != "" && o.Session.LogicalID == i.LogicalID && o.Session.Session == i.Session, i, o)
	b.snapshot(i.Session)
	b.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: i.LogicalID}, nil)
	// Force a discovery change even if the writer's own metadata was already scanned.
	writeColdPiTitle(t, f, "sibling", "another prompt", "")
	b.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	discoveryWait(t, a, func(l proto.SessionsListResult) bool {
		return len(l.Sessions) == 1 && l.Sessions[0].NativeID == "sibling"
	})
	for _, w := range []*wire{a, b} {
		hidden := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: true})
		require.That(t, len(hidden.Sessions) == 1 && hidden.Sessions[0].LogicalID == i.LogicalID, hidden)
		live := liveList(w)
		require.That(t, len(live) == 1 && live[0].Session == i.Session && live[0].Hidden && !hasEvent(w.events, proto.EventSessionClosed), live)
		w.events = nil
	}
	// Neither peer should need to resubscribe to see the next change.
	a.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: i.LogicalID}, nil)
	for _, w := range []*wire{a, b} {
		live := liveList(w)
		require.That(t, len(live) == 1 && !live[0].Hidden, live)
		patches := decodedWireEvents[proto.Patch](t, w.events, proto.EventSessionPatch)
		require.That(t, slices.ContainsFunc(patches, func(p proto.Patch) bool {
			return p.Session == i.Session && p.Meta != nil && p.Meta.LogicalID == i.LogicalID && !p.Meta.Hidden
		}), "missing restore patch", patches)
	}
}

func TestMultiBackendLogicalPiSourceAndProject(t *testing.T) {
	f := setup(t, 0)
	creator, logical := f.connectLogicalPair(t)
	i := creator.create() // sandbox fake RPC writes the fixture's first turn
	open := callResult[proto.SessionOpened](logical, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	id := open.Session.LogicalID
	require.That(t, id != "" && open.Session.Source == "pi" && open.Session.Session == i.Session, "did not adopt live Pi handle", open)
	ref := proto.SessionRef{Session: i.Session}
	logical.snapshot(i.Session)
	live := callResult[proto.SessionsLive](logical, proto.MethodSessionsLive, nil)
	require.That(t, len(live.Sessions) == 1 && live.Sessions[0].LogicalID == id && live.Sessions[0].Source == "pi", live)
	creator.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "Local alias"}, nil)
	logical.call(proto.MethodProjectsAdd, proto.ProjectAddParams{Cwd: f.root, Name: "Project alias"}, nil)
	manual := callResult[proto.ProjectsResult](logical, proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: proto.ProjectRef{Cwd: f.root, Name: "Project alias"}, Pinned: true})
	creator.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	for _, w := range []*wire{logical, creator} {
		empty := callResult[proto.SessionsLive](w, proto.MethodSessionsLive, nil)
		require.That(t, len(empty.Sessions) == 0, empty)
	}
	s := logical.snapshot(ref.Session)
	require.That(t, s.Meta.Phase == proto.PhaseCold && s.Meta.IndexName == "Local alias" && s.Meta.NativeName == "" && s.Meta.Title == "Local alias" && s.Meta.Source == "pi" && s.Meta.LogicalID == id && s.Meta.Cwd == f.root,
		s.Meta)
	ls := callResult[proto.SessionsListResult](logical, proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root, Refresh: true})
	require.That(t, len(ls.Sessions) == 1 && ls.Sessions[0].LogicalID == id && ls.Sessions[0].Session == "" && ls.Sessions[0].IndexName == "Local alias" && ls.Sessions[0].NativeName == "" && ls.Sessions[0].Title == "Local alias", ls)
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
	checkDrift := func() {
		t.Helper()
		creator.call(proto.MethodSessionModels, ref, nil)
		denied := creator.wait(creator.send(proto.MethodSessionSubmit, creator.submitParams(s.Meta.SessionInfo, "wrong project")), nil)
		require.That(t, denied != nil && denied.Code == proto.CodeUnavailable && denied.Reason == "cwd_changed", denied)
		require.That(t, before == starts(t, f.root), "project drift started a writer")
	}
	checkDrift()
	// A completed discovery pass must not turn a known CWD change into
	// a generic handoff error or authorize a resume in the wrong project.
	logical.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	waitFor(t, 3*time.Second, "catalog recorded project drift", func() bool {
		list := callResult[proto.SessionsListResult](logical, proto.MethodSessionsList, proto.SessionsListParams{LogicalIDs: []string{id}})
		return len(list.Sessions) == 1 && list.Sessions[0].Availability == "cwd_changed"
	})
	logical.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id})
	checkDrift()
}

func TestRenamedInstanceReadsAliasWithoutGrantingWrite(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	cwd := filepath.Join(root, "work")
	state := filepath.Join(root, "state")
	for _, p := range []string{cwd, state} {
		require.NoError(t, os.MkdirAll(p, 0700))
	}
	store := drivertest.New(drivertest.Config{
		Kind:          "fake",
		Namespace:     "/shared-store",
		Models:        []driver.Model{{Provider: "test", ID: "m1"}},
		PublicHistory: []string{"hello from old owner", "stored answer"},
	})
	peer := drivertest.New(drivertest.Config{
		Kind:      "fake",
		Namespace: "/peer-store",
		Models:    []driver.Model{{Provider: "test", ID: "m2"}},
	})
	key := store.Seed("native-1", cwd, "a1", []driver.Record{
		{ID: "u1", Role: "user", Text: "hello from old owner"},
		{ID: "a1", Parent: "u1", Role: "assistant", Text: "stored answer"},
	})
	// Index the session under "old-owner" only; "renamed" has never scanned it.
	idx, err := catalog.Open(state, backend.IndexFormat())
	require.NoError(t, err)
	owned, _, err := idx.Observe(ctx, "old-owner", driver.Metadata{Key: key, CWD: cwd})
	require.NoError(t, err)
	require.NoError(t, idx.Close())

	reg, err := driver.NewRegistry(
		driver.Instance{ID: "renamed", Kind: "fake", Driver: store, Health: driver.Ready},
		driver.Instance{ID: "peer", Kind: "fake", Driver: peer, Health: driver.Ready},
	)
	require.NoError(t, err)
	f, closeServer := startLogicalWire(t, daemon.Config{Token: "secret", StateDir: state, Cwd: cwd, Backends: reg, NoPlanUsage: true})
	defer closeServer()
	w := f.connect(t)
	defer w.c.CloseNow()

	byNew := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Source: "renamed"})
	require.That(t, byNew.Total == 1 && len(byNew.Sessions) == 1 && byNew.Sessions[0].LogicalID == owned.ID &&
		byNew.Sessions[0].Source == "renamed" && byNew.Sessions[0].Availability == "available", byNew)
	byOld := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Source: "old-owner"})
	require.That(t, byOld.Total == 0 && len(byOld.Sessions) == 0, byOld)

	opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: owned.ID})
	require.That(t, opened.Session.Source == "renamed" && opened.Session.Availability == "available", opened)
	snap := w.snapshot(opened.Session.Session)
	require.That(t, snap.Meta.ReadOnly && len(snap.Items) == 2 && snap.Items[0].Text == "hello from old owner" && snap.Items[1].Text == "stored answer", snap)
	hist := callResult[proto.SessionHistoryPage](w, proto.MethodSessionHistory, proto.SessionHistoryParams{
		Session:  opened.Session.Session,
		Before:   1,
		Revision: snap.Revision,
	})
	require.That(t, len(hist.Items) == 1 && hist.Items[0].Text == "hello from old owner", hist)

	// An alias authorizes cold reads only: neither handoff nor direct submission
	// may act as the absent recorded owner "old-owner".
	hoDenied := w.wait(w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session:       opened.Session.Session,
		TargetBackend: "peer",
	}), nil)
	require.That(t, hoDenied != nil && hoDenied.Code == proto.CodeUnavailable && hoDenied.Reason == proto.HandoffUnverified, hoDenied)

	models := callResult[proto.ModelsResult](w, proto.MethodSessionModels, proto.SessionRef{Session: opened.Session.Session})
	require.That(t, len(models.Routes) == 1 && models.Routes[0].BackendID == "renamed", models)
	denied := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
		OperationID: "try-write",

		Text:    "must not write under renamed alias",
		Session: opened.Session.Session,
		RouteID: models.Routes[0].RouteID,
	}), nil)
	require.That(t, denied != nil && denied.Code == proto.CodeUnavailable && denied.Reason == "history_unavailable", denied)
	c := store.Counts()
	require.That(t, c.Opened == 0 && c.Created == 0 && c.NativeSends == 0 && peer.Counts().Opened == 0, c, peer.Counts())
}
