package daemon

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestLiveSummariesFollowPublicationOrder(t *testing.T) {
	a, b := &handle{id: "a"}, &handle{id: "b"}
	s := &Server{handles: map[string]*handle{a.id: a, b.id: b}}
	first := proto.SessionInfo{Session: a.id, Phase: proto.PhaseStarting}
	second := proto.SessionInfo{Session: b.id, Phase: proto.PhaseLive}
	s.update(a, first, "")
	s.update(b, second, "")
	before := s.liveForLocked(nil).Sessions

	changed := first
	changed.Phase, changed.Title = proto.PhaseLive, "renamed"
	s.update(a, changed, "")
	after := s.liveForLocked(nil).Sessions
	require.That(t, len(before) == 2 && before[0] == first && before[1] == second, before)
	require.That(t, len(after) == 2 && after[0] == changed && after[1] == second, after)

	s.update(a, proto.SessionInfo{Session: a.id, Phase: proto.PhaseCold}, "")
	s.update(a, changed, "")
	reopened := s.liveForLocked(nil).Sessions
	require.That(t, len(reopened) == 2 && reopened[0] == second && reopened[1] == changed, reopened)
}

func TestStaleHandleRemovePreservesNewerRegistration(t *testing.T) {
	s, err := New(Config{Token: "test-token", Cwd: t.TempDir(), ColdGrace: time.Hour, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	const logicalID = "logical-replace"
	file := filepath.Join(s.cfg.Cwd, "session.jsonl")

	h1 := newHandle(s, file, s.cfg.Cwd)
	h1.logicalID = logicalID
	h1.availability = "available"
	require.NoError(t, s.startHandle(h1))

	h2 := newHandle(s, file, s.cfg.Cwd)
	h2.logicalID = logicalID
	h2.availability = "available"
	h2.phase = proto.PhaseLive
	require.NoError(t, s.startHandle(h2))
	s.update(h2, proto.SessionInfo{Session: h2.id, LogicalID: logicalID, File: file, Phase: proto.PhaseLive}, "")

	// Removing the superseded handle must not evict the newer handle from any
	// lookup index or from the live summary projection.
	s.remove(h1)

	s.mu.Lock()
	gotOld := s.handles[h1.id]
	gotNew := s.handles[h2.id]
	gotLogical := s.byLogical[logicalID]
	gotFile := s.files[file]
	live := s.liveForLocked(nil).Sessions
	s.mu.Unlock()

	require.That(t, gotOld == nil, "stale handle remained in handles")
	require.That(t, gotNew == h2, "stale removal evicted newer handle from handles")
	require.That(t, gotLogical == h2, "stale removal evicted newer handle from byLogical")
	require.That(t, gotFile == h2, "stale removal evicted newer handle from files")
	require.That(t, len(live) == 1 && live[0].Session == h2.id, "stale removal disturbed newer live entry", live)
}

func TestPrivateDraftAbsentFromByLogicalUntilAttached(t *testing.T) {
	s, err := New(Config{Token: "test-token", Cwd: t.TempDir(), ColdGrace: time.Hour, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	creator := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}

	const logicalID = "logical-private-draft"
	file := filepath.Join(s.cfg.Cwd, "draft.jsonl")
	h := newHandle(s, file, s.cfg.Cwd)
	h.logicalID = logicalID
	h.creation = &sessionCreation{op: "create-1", instance: "inst", cwd: s.cfg.Cwd, creator: creator}
	h.phase = proto.PhaseLive
	require.NoError(t, s.startHandle(h))

	// Before attachment, an unpublished draft must stay out of byLogical while
	// remaining discoverable via recoveryHandle and reserving its file path.
	s.mu.Lock()
	inHandles := s.handles[h.id] == h
	inByLogical := s.byLogical[logicalID] != nil
	inFiles := s.files[file] == h
	s.mu.Unlock()
	require.That(t, inHandles && !inByLogical && inFiles, inHandles, inByLogical, inFiles)
	require.That(t, s.recoveryHandle(logicalID) == h, "recoveryHandle missed unpublished draft")

	// After attachment, the same handle is published into byLogical with no duplicate.
	_, ok := askActor(ctx, h, func() bool {
		h.attachCreation(catalog.Logical{ID: logicalID})
		return h.creation == nil && h.availability == "available" && h.source == "inst"
	})
	require.That(t, ok)

	s.mu.Lock()
	published := s.byLogical[logicalID] == h
	handleCount := len(s.handles)
	s.mu.Unlock()
	require.That(t, published && handleCount == 1, published, handleCount)
	require.That(t, s.recoveryHandle(logicalID) == h)

	// Retiring clears all registry indexes cleanly.
	_, ok = askActor(ctx, h, func() bool {
		h.retire("closed")
		return h.retired
	})
	require.That(t, ok)
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("draft handle did not exit after retire")
	}

	s.mu.Lock()
	empty := len(s.handles) == 0 && len(s.byLogical) == 0 && len(s.files) == 0
	s.mu.Unlock()
	require.That(t, empty, "retire leaked registry entries")
	require.That(t, s.recoveryHandle(logicalID) == nil)
}

func TestColdHandleReplacedOnReopenWithoutLeakingStaleEntry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	fk := drivertest.New(drivertest.Config{})
	key := fk.Seed("n1", root, "m1", []driver.Record{{ID: "m1", Role: "user", Text: "hello"}})
	reg, err := driver.NewRegistry(driver.Instance{ID: "inst", Kind: "fake", Driver: fk, Health: driver.Ready})
	require.NoError(t, err)

	s, err := New(Config{Token: "test-token", StateDir: filepath.Join(root, "state"), Cwd: root, Backends: reg, ColdGrace: time.Hour, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	row, _, err := s.index.Observe(ctx, "inst", driver.Metadata{Key: key, CWD: root})
	require.NoError(t, err)

	// Install a cold handle with a stale availability so reopen must retire it
	// and replace it with a single fresh cold handle.
	stale := newHandle(s, "", root)
	stale.logicalID = row.ID
	stale.availability = "history_unavailable"
	stale.nativeRef = catalog.NativeRef{Instance: "inst", Key: key, Availability: "available"}
	require.NoError(t, s.startHandle(stale))

	p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}
	require.NoError(t, s.openLogical(p, 1, row.ID))

	select {
	case <-stale.done:
	case <-time.After(time.Second):
		t.Fatal("stale cold handle was not retired on reopen")
	}
	select {
	case <-p.out:
	case <-time.After(time.Second):
		t.Fatal("missing SessionOpened reply")
	}

	s.mu.Lock()
	fresh := s.byLogical[row.ID]
	count := len(s.handles)
	s.mu.Unlock()
	require.That(t, fresh != nil && fresh != stale && count == 1, fresh, stale, count)
	require.That(t, fresh.availability == "available", fresh.availability)
	require.That(t, fk.Counts().Opened == 0 && fk.Counts().Created == 0, "cold reopen started a writer", fk.Counts())
}

type scopedFakeDriver struct {
	*drivertest.Fake
	ns string
}

func (d scopedFakeDriver) Namespace() string { return d.ns }

func TestAliasSharesLogicalSessionWithoutSecondWriter(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	const ns = "ns-shared"
	fk := drivertest.New(drivertest.Config{Namespace: ns})
	scoped := scopedFakeDriver{Fake: fk, ns: ns}
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "owner", Kind: "fake", Driver: scoped, Health: driver.Unavailable},
		driver.Instance{ID: "alias", Kind: "fake", Driver: scoped, Health: driver.Ready},
	)
	require.NoError(t, err)

	s, err := New(Config{Token: "test-token", StateDir: filepath.Join(root, "state"), Cwd: root, Backends: reg, ColdGrace: time.Hour, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	s.scanner.Close() // prevent the alias from observing the key before the owner
	key := fk.Seed("shared-1", root, "m1", []driver.Record{{ID: "m1", Role: "user", Text: "shared history"}})

	// Same NativeKey observed under two configured instances yields one logical
	// session; disabling the owner leaves an alias with matching namespace as a
	// read-only fallback without duplicating the session or authorizing a writer.
	first, _, err := s.index.Observe(ctx, "owner", driver.Metadata{Key: key, CWD: root})
	require.NoError(t, err)
	second, _, err := s.index.Observe(ctx, "alias", driver.Metadata{Key: key, CWD: root})
	require.NoError(t, err)
	require.That(t, first.ID == second.ID, first, second)

	listed, err := s.logicalList(ctx, proto.SessionsListParams{Indexed: true})
	require.NoError(t, err)
	require.That(t, len(listed.Sessions) == 1 && listed.Sessions[0].LogicalID == first.ID, listed)
	require.That(t, listed.Sessions[0].Source == "owner" && listed.Sessions[0].Availability == "available", listed.Sessions[0])

	// An alias pointing to a different namespace cannot adopt the session.
	wrongNS, err := driver.NewRegistry(driver.Instance{ID: "alias", Kind: "fake", Driver: scopedFakeDriver{Fake: fk, ns: "other-ns"}, Health: driver.Ready})
	require.NoError(t, err)
	s.backends = wrongNS
	listed, err = s.logicalList(ctx, proto.SessionsListParams{Indexed: true})
	require.NoError(t, err)
	require.That(t, len(listed.Sessions) == 1 && listed.Sessions[0].Source == "owner" && listed.Sessions[0].Availability == "disabled", listed.Sessions[0])

	// With the owner disabled and alias sharing the exact namespace, cold open
	// succeeds read-only without starting a second writer.
	aliasOnly, err := driver.NewRegistry(driver.Instance{ID: "alias", Kind: "fake", Driver: scoped, Health: driver.Ready})
	require.NoError(t, err)
	s.backends = aliasOnly

	listed, err = s.logicalList(ctx, proto.SessionsListParams{Indexed: true})
	require.NoError(t, err)
	require.That(t, len(listed.Sessions) == 1 && listed.Sessions[0].LogicalID == first.ID, listed)
	require.That(t, listed.Sessions[0].Source == "alias" && listed.Sessions[0].Availability == "available", listed.Sessions[0])

	p := &peer{s: s, ctx: ctx, out: make(chan outgoing, 8)}
	require.NoError(t, s.openLogical(p, 1, first.ID))
	select {
	case <-p.out:
	case <-time.After(time.Second):
		t.Fatal("missing SessionOpened reply for alias open")
	}

	s.mu.Lock()
	h := s.byLogical[first.ID]
	s.mu.Unlock()
	require.That(t, h != nil)
	meta, ok := askActor(ctx, h, func() proto.SessionMeta { return h.snapshot.Meta })
	require.That(t, ok && meta.ReadOnly && meta.Phase == proto.PhaseCold && meta.Source == "alias", meta)
	require.That(t, fk.Counts().Opened == 0 && fk.Counts().Created == 0, "alias cold open started a writer", fk.Counts())
}

func TestOpenDuringMidPublicationDraftReturnsBindingChanged(t *testing.T) {
	for _, phase := range []proto.Phase{proto.PhaseLive, proto.PhaseCold} {
		t.Run(string(phase), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			root := t.TempDir()
			fk := drivertest.New(drivertest.Config{})
			reg, err := driver.NewRegistry(driver.Instance{ID: "inst", Kind: "fake", Driver: fk, Health: driver.Ready})
			require.NoError(t, err)

			s, err := New(Config{Token: "test-token", StateDir: filepath.Join(root, "state"), Cwd: root, Backends: reg, ColdGrace: time.Hour, NoPlanUsage: true})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })

			s.scanner.Close() // prevent discovery from binding the key before CommitCreate
			key := fk.Seed("draft-1", root, "m1", []driver.Record{{ID: "m1", Role: "user", Text: "draft turn"}})
			intent := catalog.Intent{OperationID: "create-" + string(phase), Instance: "inst", Kind: key.Kind, Namespace: key.Namespace, CWD: root}
			_, err = s.index.BeginCreate(ctx, intent)
			require.NoError(t, err)
			row, err := s.index.CommitCreate(ctx, intent.OperationID, intent.Instance, driver.Metadata{Key: key, CWD: root})
			require.NoError(t, err)

			// Simulate the window after CommitCreate persisted the native binding
			// but before attachCreation promotes this fileless draft into byLogical.
			creator := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}
			h := newHandle(s, "", root)
			h.logicalID = row.ID
			h.phase = phase
			h.nativeRef = catalog.NativeRef{Instance: "inst", Key: key, Availability: "available"}
			h.creation = &sessionCreation{op: intent.OperationID, instance: "inst", cwd: root, creator: creator, key: key}
			require.NoError(t, s.startHandle(h))
			_, ok := askActor(ctx, h, func() bool { return true })
			require.That(t, ok)

			caller := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}
			err = s.openLogical(caller, 1, row.ID)
			var problem *proto.Error
			require.That(t, errors.As(err, &problem) && problem.Code == proto.CodeUnavailable && problem.Reason == "binding_changed", err)

			s.mu.Lock()
			countBefore := len(s.handles)
			inByLogicalBefore := s.byLogical[row.ID] != nil
			s.mu.Unlock()
			retiredBefore, ok := askActor(ctx, h, func() bool { return h.retired })
			require.That(t, ok && !retiredBefore && countBefore == 1 && !inByLogicalBefore,
				"mid-publication open retired or duplicated draft", retiredBefore, countBefore, inByLogicalBefore)

			// Once attachCreation finishes, openLogical reuses the same handle.
			_, ok = askActor(ctx, h, func() bool {
				h.attachCreation(row)
				return h.creation == nil
			})
			require.That(t, ok)

			require.NoError(t, s.openLogical(caller, 2, row.ID))
			select {
			case <-caller.out:
			case <-time.After(time.Second):
				t.Fatal("missing SessionOpened reply after draft publication")
			}

			s.mu.Lock()
			published := s.byLogical[row.ID]
			countAfter := len(s.handles)
			s.mu.Unlock()
			require.That(t, published == h && countAfter == 1, published, h, countAfter)
			require.That(t, fk.Counts().Opened == 0 && fk.Counts().Created == 0, fk.Counts())
		})
	}
}

func TestMidPublicationDraftGuardsMutationAndAppliesHide(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	fk := drivertest.New(drivertest.Config{})
	reg, err := driver.NewRegistry(driver.Instance{ID: "inst", Kind: "fake", Driver: fk, Health: driver.Ready})
	require.NoError(t, err)

	s, err := New(Config{Token: "test-token", StateDir: filepath.Join(root, "state"), Cwd: root, Backends: reg, ColdGrace: time.Hour, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	s.scanner.Close() // prevent discovery from binding the key before CommitCreate
	key := fk.Seed("draft-mut", root, "m1", []driver.Record{{ID: "m1", Role: "user", Text: "draft turn"}})
	intent := catalog.Intent{OperationID: "create-mut", Instance: "inst", Kind: key.Kind, Namespace: key.Namespace, CWD: root}
	_, err = s.index.BeginCreate(ctx, intent)
	require.NoError(t, err)
	row, err := s.index.CommitCreate(ctx, intent.OperationID, intent.Instance, driver.Metadata{Key: key, CWD: root})
	require.NoError(t, err)

	creator := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}
	h := newHandle(s, "", root)
	h.logicalID = row.ID
	h.phase = proto.PhaseLive
	h.nativeRef = catalog.NativeRef{Instance: "inst", Key: key, Availability: "available"}
	h.creation = &sessionCreation{op: intent.OperationID, instance: "inst", cwd: root, creator: creator, key: key}
	require.NoError(t, s.startHandle(h))
	_, ok := askActor(ctx, h, func() bool { return true })
	require.That(t, ok)

	// In the post-CommitCreate / pre-publishHandle window, withLogicalMutation
	// must still find the draft via recoveryHandle and refuse without mutating.
	mutated := false
	err = s.withLogicalMutation(ctx, row, false, nil, func(nativeCommit) error {
		mutated = true
		return nil
	})
	var problem *proto.Error
	require.That(t, errors.As(err, &problem) && problem.Code == proto.CodeUnavailable && problem.Reason == "writer_busy", err)
	require.That(t, !mutated, "withLogicalMutation bypassed mid-publication draft actor")

	// publishLogicalEdit must also reach the draft handle so h.hidden does not
	// drift from SQLite once publishHandle promotes h into byLogical.
	s.publishLogicalEdit(row.ID, proto.MethodSessionsHide)
	hidden, ok := askActor(ctx, h, func() bool { return h.hidden })
	require.That(t, ok && hidden, "publishLogicalEdit dropped hide on mid-publication draft")
}

func TestOpenRefusesRetiringColdHandleWithInFlightWork(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*handle)
	}{
		{
			name:  "opening_writer",
			setup: func(h *handle) { h.routes.opening = "inst" },
		},
		{
			name: "preparing_input",
			setup: func(h *handle) {
				h.routes.sending = &routeInput{op: catalog.Operation{ID: "preparing-1", State: "registered"}}
			},
		},
		{
			name:  "cleanup_fenced",
			setup: func(h *handle) { h.routes.cleanupFenced = true },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			root := t.TempDir()
			fk := drivertest.New(drivertest.Config{})
			key := fk.Seed("cold-work-"+tc.name, root, "m1", []driver.Record{{ID: "m1", Role: "user", Text: "hello"}})
			reg, err := driver.NewRegistry(driver.Instance{ID: "inst", Kind: "fake", Driver: fk, Health: driver.Ready})
			require.NoError(t, err)

			s, err := New(Config{Token: "test-token", StateDir: filepath.Join(root, "state"), Cwd: root, Backends: reg, ColdGrace: time.Hour, NoPlanUsage: true})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })

			row, _, err := s.index.Observe(ctx, "inst", driver.Metadata{Key: key, CWD: root})
			require.NoError(t, err)

			// Cold handle whose cached availability mismatches current catalog,
			// but which holds pending open / preparing input / cleanup fence.
			h := newHandle(s, "", root)
			h.logicalID = row.ID
			h.phase = proto.PhaseCold
			h.availability = "history_unavailable"
			h.nativeRef = catalog.NativeRef{Instance: "inst", Key: key, Availability: "available"}
			tc.setup(h)
			require.NoError(t, s.startHandle(h))
			_, ok := askActor(ctx, h, func() bool { return true })
			require.That(t, ok)

			caller := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}
			err = s.openLogical(caller, 1, row.ID)
			var problem *proto.Error
			require.That(t, errors.As(err, &problem) && problem.Code == proto.CodeUnavailable && problem.Reason == "binding_changed", err)

			retired, ok := askActor(ctx, h, func() bool { return h.retired })
			require.That(t, ok && !retired, "openLogical retired cold handle with in-flight work")
			require.That(t, s.logicalHandle(row.ID) == h, "handle evicted from byLogical")
		})
	}
}

func TestOpenDistinguishesPendingMissingAndUnavailable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	fkReady := drivertest.New(drivertest.Config{Namespace: "ns-ready"})
	fkBroken := drivertest.New(drivertest.Config{Namespace: "ns-broken"})
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "ready", Kind: "fake", Driver: fkReady, Health: driver.Ready},
		driver.Instance{ID: "broken", Kind: "fake", Driver: fkBroken, Health: driver.Unavailable},
	)
	require.NoError(t, err)

	s, err := New(Config{Token: "test-token", StateDir: filepath.Join(root, "state"), Cwd: root, Backends: reg, ColdGrace: time.Hour, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	s.scanner.Close() // keep manual BeginScan/NoteMissing deterministic without concurrent scan passes

	keyMissing := fkReady.Seed("missing-1", root, "m1", []driver.Record{{ID: "m1", Role: "user", Text: "missing"}})
	keyUnavailable := fkBroken.Seed("unavail-1", root, "m1", []driver.Record{{ID: "m1", Role: "user", Text: "unavail"}})

	// 1. Pending identity (unbound draft): boundSession and non-creator open both
	// report unavailable/identity_pending. Use a separate namespace so the active
	// creation fence does not block observing keyMissing below.
	draft, err := s.index.BeginCreate(ctx, catalog.Intent{
		OperationID: "create-pending", Instance: "ready", Kind: "fake", Namespace: "ns-draft", CWD: root,
	})
	require.NoError(t, err)
	_, err = s.boundSession(ctx, draft.ID)
	var problem *proto.Error
	require.That(t, errors.As(err, &problem) && problem.Code == proto.CodeUnavailable && problem.Reason == "identity_pending", err)

	creator := &peer{s: s, ctx: ctx, cancel: cancel, device: "dev-a", out: make(chan outgoing, 8)}
	other := &peer{s: s, ctx: ctx, cancel: cancel, device: "dev-b", out: make(chan outgoing, 8)}
	dh := newHandle(s, "", root)
	dh.logicalID = draft.ID
	dh.phase = proto.PhaseLive
	dh.creation = &sessionCreation{op: "create-pending", instance: "ready", cwd: root, creator: creator}
	require.NoError(t, s.startHandle(dh))
	_, ok := askActor(ctx, dh, func() bool { return true })
	require.That(t, ok)

	err = s.openLogical(other, 1, draft.ID)
	require.That(t, errors.As(err, &problem) && problem.Code == proto.CodeUnavailable && problem.Reason == "identity_pending", err)

	// 2. Missing native file vs unavailable backend vs disabled backend.
	missingRow, _, err := s.index.Observe(ctx, "ready", driver.Metadata{Key: keyMissing, CWD: root})
	require.NoError(t, err)
	tok, err := s.index.BeginScan(ctx, "ready", keyMissing.Namespace)
	require.NoError(t, err)
	require.NoError(t, s.index.FinishScan(ctx, tok, true))
	changed, err := s.index.NoteMissing(ctx, tok, keyMissing, driver.ErrNotFound)
	require.NoError(t, err)
	require.That(t, changed)
	missingRef, err := s.index.NativeRef(ctx, missingRow.ID)
	require.NoError(t, err)
	src, avail := s.describe(missingRef)
	require.That(t, src == "ready" && avail == "missing", src, avail)

	unavailRow, _, err := s.index.Observe(ctx, "broken", driver.Metadata{Key: keyUnavailable, CWD: root})
	require.NoError(t, err)
	unavailRef, err := s.index.NativeRef(ctx, unavailRow.ID)
	require.NoError(t, err)
	// When the configured instance still matches the native key (even if writer
	// health is Unavailable), cold history stays readable; when the instance's
	// configured driver/namespace no longer matches, describe reports "unavailable".
	src, avail = s.describe(unavailRef)
	require.That(t, src == "broken" && avail == "available", src, avail)
	mismatchReg, err := driver.NewRegistry(
		driver.Instance{ID: "ready", Kind: "fake", Driver: fkReady, Health: driver.Ready},
		driver.Instance{ID: "broken", Kind: "other", Driver: fkBroken, Health: driver.Unavailable},
	)
	require.NoError(t, err)
	s.backends = mismatchReg
	src, avail = s.describe(unavailRef)
	require.That(t, src == "broken" && avail == "unavailable", src, avail)

	disabledRef := catalog.NativeRef{Instance: "removed", Key: keyUnavailable, Availability: "available"}
	src, avail = s.describe(disabledRef)
	require.That(t, src == "removed" && avail == "disabled", src, avail)
}

func TestOverlaySummaryHandlesEnforcesFullIdentityAndDraftException(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session.jsonl")
	oldKey := driver.NativeKey{Kind: "pi", Namespace: "ns", ID: "same-id", Discriminator: "inode-1"}
	newKey := driver.NativeKey{Kind: "pi", Namespace: "ns", ID: "same-id", Discriminator: "inode-2"}

	// 1. A published handle in s.files must never bleed onto another logical
	// session or different NativeKey.Discriminator sharing the same file path.
	published := &handle{
		id:        "h-old",
		file:      file,
		logicalID: "logical-old",
		nativeRef: catalog.NativeRef{Instance: "pi", Key: oldKey, Availability: "available"},
		listed: proto.SessionInfo{
			Session: "h-old", LogicalID: "logical-old", NativeID: "same-id",
			Source: "pi", File: file, Phase: proto.PhaseLive, Status: "idle", Title: "Old Title",
		},
		listedFirstMessage: "Old Title",
	}
	s := &Server{
		byLogical: map[string]*handle{"logical-old": published},
		files:     map[string]*handle{file: published},
	}
	rows := []proto.SessionSummary{
		{LogicalID: "logical-old", NativeID: "same-id", Source: "pi", File: file},
		{LogicalID: "logical-new", NativeID: "same-id", Source: "pi", File: file},
	}
	refs := []catalog.NativeRef{
		{Instance: "pi", Key: oldKey, Availability: "available"},
		{Instance: "pi", Key: newKey, Availability: "available"},
	}
	s.overlaySummaryHandles(rows, refs)
	require.That(t, rows[0].Session == "h-old" && rows[0].Status == "idle" && rows[0].FirstMessage == "Old Title", rows[0])
	require.That(t, rows[1].Session == "" && rows[1].Status == "" && rows[1].FirstMessage == "", rows[1])

	// 2. An unpublished draft in s.files still overlays its own logical row
	// when both logicalID and full NativeKey match, without bleeding onto a
	// different logical session or discriminator at the same path.
	draft := &handle{
		id:        "h-draft",
		file:      file,
		logicalID: "logical-draft",
		creation:  &sessionCreation{op: "op-draft", instance: "pi"},
		nativeRef: catalog.NativeRef{Instance: "pi", Key: oldKey, Availability: "available"},
		listed: proto.SessionInfo{
			Session: "h-draft", LogicalID: "logical-draft", NativeID: "same-id",
			File: file, Phase: proto.PhaseLive, Status: "running", Title: "Draft Prompt",
		},
		listedFirstMessage: "Draft Prompt",
	}
	s.byLogical = map[string]*handle{}
	s.files = map[string]*handle{file: draft}
	draftRows := []proto.SessionSummary{
		{LogicalID: "logical-draft", NativeID: "same-id", Source: "pi", File: file},
		{LogicalID: "logical-draft", NativeID: "same-id", Source: "pi", File: file},
		{LogicalID: "logical-other", NativeID: "same-id", Source: "pi", File: file},
	}
	draftRefs := []catalog.NativeRef{
		{Instance: "pi", Key: oldKey, Availability: "available"},
		{Instance: "pi", Key: newKey, Availability: "available"},
		{Instance: "pi", Key: oldKey, Availability: "available"},
	}
	s.overlaySummaryHandles(draftRows, draftRefs)
	require.That(t, draftRows[0].Session == "h-draft" && draftRows[0].Status == "running" && draftRows[0].FirstMessage == "Draft Prompt", draftRows[0])
	require.That(t, draftRows[1].Session == "" && draftRows[1].FirstMessage == "", draftRows[1])
	require.That(t, draftRows[2].Session == "" && draftRows[2].FirstMessage == "", draftRows[2])
}

func TestRecoveryHandleWithPublishedAndDraftHandles(t *testing.T) {
	s := &Server{
		handles:   make(map[string]*handle, 64),
		byLogical: make(map[string]*handle, 64),
	}
	for i := range 64 {
		id := fmt.Sprintf("logical-%d", i)
		h := &handle{id: fmt.Sprintf("h-%d", i), logicalID: id}
		s.handles[h.id] = h
		s.byLogical[id] = h
	}
	// All handles published: hits resolve via byLogical, misses return nil cleanly.
	require.That(t, s.recoveryHandle("logical-42") == s.byLogical["logical-42"])
	require.That(t, s.recoveryHandle("missing") == nil)

	// Adding an unpublished draft (present in handles, absent from byLogical)
	// stays discoverable via recoveryHandle until published or removed.
	draft := &handle{id: "h-draft", logicalID: "logical-draft", creation: &sessionCreation{op: "op-1"}}
	s.handles[draft.id] = draft
	require.That(t, s.recoveryHandle("logical-draft") == draft)
	require.That(t, s.recoveryHandle("missing") == nil)

	s.publishHandle(draft, draft.logicalID, "inst")
	require.That(t, s.byLogical["logical-draft"] == draft)
	require.That(t, s.recoveryHandle("logical-draft") == draft)
	require.That(t, s.recoveryHandle("missing") == nil)
}

// Compile-time check that backend.IndexFormat remains usable without schema changes.
var _ = backend.IndexFormat
