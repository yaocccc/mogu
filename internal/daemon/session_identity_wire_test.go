//go:build linux

package daemon_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestConcurrentFileAndLogicalOpenKeepsBothSubscribers(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connectLogicalPair(t)
	i := saved(t, a)
	require.That(t, i.LogicalID != "" && i.File != "" && starts(t, f.root) == 1, i)
	require.That(t, len(liveList(a)) == 0, "saved session unexpectedly live")

	// Open the same cold session concurrently by file and by logicalId.
	gate := make(chan struct{})
	var wg sync.WaitGroup
	var openA, openB proto.SessionOpened
	wg.Go(func() {
		<-gate
		a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &openA)
	})
	wg.Go(func() {
		<-gate
		b.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}, &openB)
	})
	close(gate)
	wg.Wait()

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

	// Releasing the writer returns the handle to cold without dropping either subscriber.
	a.events, b.events = nil, nil
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: handleID}, nil)
	waitFor(t, 3*time.Second, "writer released to cold", func() bool {
		return len(liveList(a)) == 0
	})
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

	// Neither delete nor rename by path may act on the replacement file while
	// the open handle still refers to the original inode/identity.
	delErr := a.wait(a.send(proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: i.File, Force: true}), nil)
	require.That(t, delErr != nil, "delete succeeded on replaced file")

	renErr := a.wait(a.send(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "hijacked"}), nil)
	require.That(t, renErr != nil, "rename succeeded on replaced file")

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
		waitFor(t, 2*time.Second, "old cold handle closed", func() bool {
			return hasEvent(a.events, proto.EventSessionClosed)
		})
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
