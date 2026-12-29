//go:build linux

package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestConcurrentFileAndLogicalOpenKeepsBothSubscribers(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connectLogicalPair(t)
	i := saved(t, a)
	require.That(t, i.LogicalID != "" && i.File != "" && starts(t, f.root) == 1, i)
	require.That(t, len(liveList(a)) == 0, "saved session unexpectedly live")

	// Open the same cold session concurrently by file and by logicalId without
	// calling testing.T.Fatal from worker goroutines.
	encodeOpen := func(w *wire, params proto.SessionOpenParams) (uint64, []byte) {
		w.next++
		raw, err := json.Marshal(params)
		require.NoError(t, err)
		frame, err := json.Marshal(proto.Frame{ID: w.next, Method: proto.MethodSessionOpen, Params: raw})
		require.NoError(t, err)
		return w.next, frame
	}
	idA, frameA := encodeOpen(a, proto.SessionOpenParams{File: i.File})
	idB, frameB := encodeOpen(b, proto.SessionOpenParams{LogicalID: i.LogicalID})

	gate := make(chan struct{})
	var errA, errB error
	var wg sync.WaitGroup
	wg.Go(func() {
		<-gate
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		errA = a.c.Write(ctx, websocket.MessageText, frameA)
	})
	wg.Go(func() {
		<-gate
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		errB = b.c.Write(ctx, websocket.MessageText, frameB)
	})
	close(gate)
	wg.Wait()
	require.NoError(t, errA)
	require.NoError(t, errB)

	var openA, openB proto.SessionOpened
	a.mustWait(idA, &openA)
	b.mustWait(idB, &openB)

	require.That(t, openA.Session.Session != "" && openA.Session.Session == openB.Session.Session,
		"concurrent file and logical opens produced separate handles", openA.Session, openB.Session)
	require.That(t, openA.Session.LogicalID == i.LogicalID && openB.Session.LogicalID == i.LogicalID, openA, openB)

	handleID := openA.Session.Session
	snapA := a.snapshot(handleID)
	snapB := b.snapshot(handleID)
	require.That(t, snapA.Meta.Phase == proto.PhaseCold && snapB.Meta.Phase == proto.PhaseCold, snapA.Meta, snapB.Meta)
	require.That(t, len(snapA.Items) > 0 && len(snapB.Items) == len(snapA.Items), len(snapA.Items), len(snapB.Items))
	require.That(t, starts(t, f.root) == 1 && len(liveList(a)) == 0, "cold open started a writer")

	subCount, present := f.s.SubscriberCount(handleID)
	require.That(t, present && subCount == 2, subCount, present)

	// First write starts at most one writer and keeps both subscribers attached.
	a.call(proto.MethodSessionModels, proto.SessionRef{Session: handleID}, nil)
	op := a.turn(snapA.Meta.SessionInfo, "first concurrent open write")
	a.waitPiTurn(op)
	require.That(t, starts(t, f.root) == 2, "first write started unexpected number of writers", starts(t, f.root))
	require.That(t, len(liveList(a)) == 1 && liveList(a)[0].Session == handleID, liveList(a))

	// A pending history read can invalidate the graceful close's idle proof.
	// Observe settlement without taking a snapshot (which would resubscribe).
	waitFor(t, 3*time.Second, "verified history before graceful close", func() bool {
		return f.s.SessionRefreshIdle(handleID)
	})
	// Releasing the writer returns the handle to cold without dropping either subscriber.
	a.events, b.events = nil, nil
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: handleID}, nil)
	waitFor(t, 3*time.Second, "writer released to cold", func() bool {
		return len(liveList(a)) == 0
	})
	// Drain b's socket so any queued session.closed event is observed before asserting.
	require.That(t, len(liveList(b)) == 0, "second subscriber still saw live session")
	subCount, present = f.s.SubscriberCount(handleID)
	require.That(t, present && subCount == 2, "writer release dropped subscribers", subCount, present)
	require.That(t, !hasEvent(a.events, proto.EventSessionClosed) && !hasEvent(b.events, proto.EventSessionClosed),
		"writer release closed subscribers")

	afterA := a.snapshot(handleID)
	afterB := b.snapshot(handleID)
	require.That(t, afterA.Meta.Phase == proto.PhaseCold && afterB.Meta.Phase == proto.PhaseCold, afterA.Meta, afterB.Meta)
}

func TestReplacedFileBlocksDeleteAndRename(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := saved(t, a)
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	a.snapshot(opened.Session.Session)

	// Replace the file at the exact same path with a different inode and native ID.
	replacement := []byte(fmt.Sprintf(
		"{\"type\":\"session\",\"id\":\"replacement-native\",\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u1\",\"message\":{\"role\":\"user\",\"content\":\"do not delete\"}}\n",
		f.root,
	))
	tmp := filepath.Join(filepath.Dir(i.File), "replacement.tmp")
	require.NoError(t, os.WriteFile(tmp, replacement, 0600))
	require.NoError(t, os.Rename(tmp, i.File))

	// Neither delete (by path or logicalId) nor rename by path may act on the
	// replacement file while the open handle still refers to the original inode/identity.
	delErr := a.wait(a.send(proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: i.File, Force: true}), nil)
	require.That(t, delErr != nil && delErr.Code == proto.CodeBadRequest, "expected bad_request deleting replaced file by path", delErr)

	delLogicalErr := a.wait(a.send(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: i.LogicalID, Force: true}), nil)
	require.That(t, delLogicalErr != nil && delLogicalErr.Code == proto.CodeUnavailable && delLogicalErr.Reason == "unverified_identity",
		"expected unavailable/unverified_identity deleting replaced file by logicalId", delLogicalErr)

	renErr := a.wait(a.send(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "hijacked"}), nil)
	require.That(t, renErr != nil && renErr.Code == proto.CodeBadRequest, "expected bad_request renaming replaced file", renErr)

	after, err := os.ReadFile(i.File)
	require.NoError(t, err)
	require.That(t, bytes.Equal(after, replacement), "replacement file was altered or removed")
}

func TestReplacedFileEvictsColdHandleAndProtectsLiveHandle(t *testing.T) {
	t.Run("cold_reopen_evicts_old_file_handle", func(t *testing.T) {
		f := setup(t, 0)
		a := f.connect(t)
		i := saved(t, a)
		openedA := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
		a.snapshot(openedA.Session.Session)
		require.That(t, starts(t, f.root) == 1 && len(liveList(a)) == 0)

		replacement := []byte(fmt.Sprintf(
			"{\"type\":\"session\",\"id\":\"replacement-cold\",\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u1\",\"message\":{\"role\":\"user\",\"content\":\"fresh replacement\"}}\n",
			f.root,
		))
		tmp := filepath.Join(filepath.Dir(i.File), "replacement-cold.tmp")
		require.NoError(t, os.WriteFile(tmp, replacement, 0600))
		require.NoError(t, os.Rename(tmp, i.File))

		a.events = nil
		openedB := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
		require.That(t, openedB.Session.Session != "" && openedB.Session.Session != openedA.Session.Session, openedA, openedB)
		require.That(t, openedB.Session.LogicalID != "" && openedB.Session.LogicalID != i.LogicalID, openedB, i)
		snapB := a.snapshot(openedB.Session.Session)
		require.That(t, snapB.Meta.Phase == proto.PhaseCold && len(snapB.Items) == 1 && snapB.Items[0].Text == "fresh replacement", snapB)
		require.That(t, starts(t, f.root) == 1 && len(liveList(a)) == 0, "cold replacement reopen started a writer")
		for !hasEvent(a.events, proto.EventSessionClosed) {
			a.read()
		}
	})

	t.Run("live_file_handle_blocks_replacement_open", func(t *testing.T) {
		f := setup(t, 0)
		a := f.connect(t)
		i := saved(t, a)
		openedA := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
		snapA := a.snapshot(openedA.Session.Session)
		a.call(proto.MethodSessionModels, proto.SessionRef{Session: openedA.Session.Session}, nil)
		op := a.turn(snapA.Meta.SessionInfo, "make handle live")
		a.waitPiTurn(op)
		require.That(t, len(liveList(a)) == 1 && liveList(a)[0].Session == openedA.Session.Session)

		replacement := []byte(fmt.Sprintf(
			"{\"type\":\"session\",\"id\":\"replacement-live\",\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u1\",\"message\":{\"role\":\"user\",\"content\":\"blocked replacement\"}}\n",
			f.root,
		))
		tmp := filepath.Join(filepath.Dir(i.File), "replacement-live.tmp")
		require.NoError(t, os.WriteFile(tmp, replacement, 0600))
		require.NoError(t, os.Rename(tmp, i.File))

		err := a.wait(a.send(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "binding_changed", err)
		require.That(t, len(liveList(a)) == 1 && liveList(a)[0].Session == openedA.Session.Session, "live handle was evicted")
	})
}

func TestReviewSameIDReplacementList(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := saved(t, a)
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	snap := a.snapshot(opened.Session.Session)
	a.call(proto.MethodSessionModels, proto.SessionRef{Session: opened.Session.Session}, nil)
	op := a.turn(snap.Meta.SessionInfo, "old live prompt")
	a.waitPiTurn(op)
	require.That(t, len(liveList(a)) == 1 && liveList(a)[0].Session == opened.Session.Session)

	// Replace the file at the exact same path with a new inode that keeps the
	// same native session ID in its header.
	replacement := []byte(fmt.Sprintf(
		"{\"type\":\"session\",\"id\":%q,\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u-new\",\"message\":{\"role\":\"user\",\"content\":\"new replacement prompt\"}}\n",
		i.NativeID, f.root,
	))
	tmp := filepath.Join(filepath.Dir(i.File), "same-id-replacement.tmp")
	require.NoError(t, os.WriteFile(tmp, replacement, 0600))
	require.NoError(t, os.Rename(tmp, i.File))

	a.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	var replaced proto.SessionSummary
	waitFor(t, 3*time.Second, "replacement session discovered", func() bool {
		ls := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Indexed: true})
		for _, row := range ls.Sessions {
			if row.LogicalID != i.LogicalID && row.NativeID == i.NativeID {
				replaced = row
				return true
			}
		}
		return false
	})

	require.That(t, replaced.Session == "" && replaced.Status == "",
		"same-ID replacement inherited old running handle", replaced)
	require.That(t, replaced.IndexName == "" && replaced.NativeName == "" && replaced.FirstMessage != snap.Meta.Title,
		"same-ID replacement inherited old title/firstMessage", replaced, snap.Meta.Title)

	// Renaming the old live session must also never bleed onto the replacement row.
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: i.LogicalID, Name: "Old Running Alias"}, nil)
	ls := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Indexed: true})
	var oldRow, newRow proto.SessionSummary
	for _, row := range ls.Sessions {
		switch row.LogicalID {
		case i.LogicalID:
			oldRow = row
		case replaced.LogicalID:
			newRow = row
		}
	}
	require.That(t, oldRow.LogicalID == i.LogicalID && oldRow.Session == opened.Session.Session && oldRow.IndexName == "Old Running Alias", oldRow)
	require.That(t, newRow.LogicalID == replaced.LogicalID && newRow.Session == "" && newRow.Status == "" && newRow.IndexName == "" && newRow.NativeName == "",
		"replacement row inherited live handle or alias from old session", newRow)

	// Opening the replacement while the old handle is live still refuses cleanly
	// with binding_changed (consistent with sessions.list showing no shared handle).
	openErr := a.wait(a.send(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: replaced.LogicalID}), nil)
	require.That(t, openErr != nil && openErr.Code == proto.CodeUnavailable && openErr.Reason == "binding_changed", openErr)
}

func TestReviewStaleOpenEvictsCurrentReader(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connectLogicalPair(t)
	i := saved(t, a)
	require.That(t, i.LogicalID != "" && i.File != "" && starts(t, f.root) == 1, i)

	// 1. Hide old session A so its catalog native row still points to i.File.
	a.call(proto.MethodSessionsHide, proto.SessionsDeleteParams{LogicalID: i.LogicalID}, nil)

	// 2. Replace i.File on disk with a new file for session B.
	replacement := []byte(fmt.Sprintf(
		"{\"type\":\"session\",\"id\":\"replacement-current-reader\",\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u-b\",\"message\":{\"role\":\"user\",\"content\":\"session B content\"}}\n",
		f.root,
	))
	tmp := filepath.Join(filepath.Dir(i.File), "current-reader.tmp")
	require.NoError(t, os.WriteFile(tmp, replacement, 0600))
	require.NoError(t, os.Rename(tmp, i.File))

	// 3. Client a opens replacement session B and keeps a cold subscription.
	openedB := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	require.That(t, openedB.Session.Session != "" && openedB.Session.LogicalID != "" && openedB.Session.LogicalID != i.LogicalID, openedB, i)
	snapB := a.snapshot(openedB.Session.Session)
	require.That(t, snapB.Meta.Phase == proto.PhaseCold && len(snapB.Items) == 1 && snapB.Items[0].Text == "session B content", snapB)
	subCount, present := f.s.SubscriberCount(openedB.Session.Session)
	require.That(t, present && subCount == 1, subCount, present)

	// 4. Client b tries to open stale hidden session A by its old logicalId.
	a.events = nil
	errA := b.wait(b.send(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}), nil)
	require.That(t, errA != nil && errA.Code == proto.CodeUnavailable && errA.Reason == "unverified_identity",
		"expected unverified_identity for stale hidden session A", errA)

	// Drain a's socket before checking events: B's subscriber must never be closed.
	require.That(t, len(liveList(a)) == 0, "stale open unexpectedly started a writer")
	require.That(t, !hasEvent(a.events, proto.EventSessionClosed),
		"stale open of A evicted valid cold handle for B", a.events)
	subCount, present = f.s.SubscriberCount(openedB.Session.Session)
	require.That(t, present && subCount == 1, "B's handle or subscriber was lost", subCount, present)
	require.That(t, starts(t, f.root) == 1, "stale open started a writer")
}
