//go:build linux

package daemon_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func indexedPiForLoss(t *testing.T) (*wire, proto.SessionSummary) {
	t.Helper()
	cfg := richJourneyConfig(t, "pi")
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	row := discoveryWait(t, w, func(l proto.SessionsListResult) bool {
		return discoveryStatus(l, "pi").Complete && len(l.Sessions) == 1
	}).Sessions[0]
	file := filepath.Join(cfg.AgentDir, "sessions", "project", "original.jsonl")
	require.That(t, row.File == file && row.LogicalID != "" && row.Availability == "available", row)
	return w, row
}

func scanMissingPi(t *testing.T, w *wire, id string) proto.SessionSummary {
	t.Helper()
	w.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	var missing proto.SessionSummary
	discoveryWait(t, w, func(l proto.SessionsListResult) bool {
		for _, row := range l.Sessions {
			if row.LogicalID == id && row.Availability == "missing" {
				missing = row
				return true
			}
		}
		return false
	})
	return missing
}

func requirePiGone(t *testing.T, w *wire, id string) {
	t.Helper()
	for _, hidden := range []bool{false, true} {
		l := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: hidden})
		for _, row := range l.Sessions {
			require.That(t, row.LogicalID != id, "deleted Pi still listed", hidden, row)
		}
	}
	w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: id})
}

func TestMissingPiDelete(t *testing.T) {
	for _, mode := range []string{"file", "file_after_scan", "logicalId_after_scan", "archivedId"} {
		t.Run(mode, func(t *testing.T) {
			w, row := indexedPiForLoss(t)
			if mode == "archivedId" {
				w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: row.LogicalID}, nil)
			}
			require.NoError(t, os.Remove(row.File))
			var del proto.SessionsDeleteParams
			switch mode {
			case "file":
				// Use the still-available listing, without a refresh.
				del.File = row.File
			case "file_after_scan":
				// Clients can still have the file alias from before the scan.
				scanMissingPi(t, w, row.LogicalID)
				del.File = row.File
			case "archivedId":
				del.ArchivedID = row.LogicalID
			case "logicalId_after_scan":
				missing := scanMissingPi(t, w, row.LogicalID)
				require.That(t, missing.File == "" && missing.NativeDelete, missing)
				del.LogicalID = missing.LogicalID
				rename := proto.SessionsRenameParams{LogicalID: row.LogicalID, Name: "cannot revive"}
				require.That(t, w.wait(w.send(proto.MethodSessionsRename, rename), nil) != nil, "renamed missing Pi")
				_, err := os.Lstat(row.File)
				require.That(t, os.IsNotExist(err), "rename recreated history", err)
			}
			w.call(proto.MethodSessionsDelete, del, nil)
			requirePiGone(t, w, row.LogicalID)
		})
	}
}

func TestMissingPiDeleteOpenColdTab(t *testing.T) {
	w, row := indexedPiForLoss(t)
	o := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
	require.That(t, o.Session.Session != "", o)
	// Lose the whole project directory; the sessions root itself stays.
	dir := filepath.Dir(row.File)
	require.NoError(t, os.RemoveAll(dir))
	_, err := os.Stat(filepath.Dir(dir))
	require.NoError(t, err)
	w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: row.File}, nil)
	requirePiGone(t, w, row.LogicalID)
	_, err = os.Lstat(dir)
	require.That(t, os.IsNotExist(err), "delete recreated project dir", err)
}

func TestMissingPiDeleteSecondInstance(t *testing.T) {
	// Both files have the same native ID and relative path.
	cfg, files := reviewTwoPi(t)
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	row := reviewSecondRow(t, w)
	require.That(t, row.LogicalID != "" && row.File == "" && row.NativeDelete, row)
	require.NoError(t, os.Remove(files[1]))
	missing := scanMissingPi(t, w, row.LogicalID)
	require.That(t, missing.File == "" && missing.NativeDelete, missing)
	w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: row.LogicalID}, nil)
	requirePiGone(t, w, row.LogicalID)
	left := discoveryList(w).Sessions
	require.That(t, len(left) == 1 && left[0].File == files[0] && left[0].NativeID == row.NativeID, left)
	_, err := os.Stat(files[0])
	require.NoError(t, err)
}

func refuseMissingPiDelete(t *testing.T, w *wire, del proto.SessionsDeleteParams) {
	t.Helper()
	if w.wait(w.send(proto.MethodSessionsDelete, del), nil) == nil {
		t.Fatalf("unexpected delete success: %+v", del)
	}
}

func TestMissingPiDeleteRequiresProof(t *testing.T) {
	for _, mode := range []string{"unindexed", "root_offline", "root_replaced", "dangling_parent", "replacement_after_scan"} {
		t.Run(mode, func(t *testing.T) {
			w, row := indexedPiForLoss(t)
			dir := filepath.Dir(row.File)
			del := proto.SessionsDeleteParams{File: row.File}
			var original []byte
			switch mode {
			case "unindexed":
				del.File = filepath.Join(dir, "unknown.jsonl")
			case "root_offline":
				root := filepath.Dir(dir)
				require.NoError(t, os.Rename(root, root+".offline"))
			case "root_replaced":
				// An empty directory at the old path is not the pinned root.
				root := filepath.Dir(dir)
				require.NoError(t, os.Rename(root, root+".moved"))
				require.NoError(t, os.Mkdir(root, 0700))
			case "dangling_parent":
				// Exercise the native ID path, not the default file validator.
				w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: row.LogicalID}, nil)
				del = proto.SessionsDeleteParams{ArchivedID: row.LogicalID}
				require.NoError(t, os.Rename(dir, dir+".offline"))
				require.NoError(t, os.Symlink(dir+".absent", dir))
			case "replacement_after_scan":
				// Keep the old inode alive and put identical bytes at the stale locator.
				var err error
				original, err = os.ReadFile(row.File)
				require.NoError(t, err)
				require.NoError(t, os.Rename(row.File, row.File+".old"))
				missing := scanMissingPi(t, w, row.LogicalID)
				require.That(t, missing.File == "" && missing.NativeDelete, missing)
				require.NoError(t, os.WriteFile(row.File, original, 0600))
				del = proto.SessionsDeleteParams{LogicalID: missing.LogicalID}
			}
			refuseMissingPiDelete(t, w, del)
			rows := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: del.ArchivedID != ""}).Sessions
			require.That(t, len(rows) == 1 && rows[0].LogicalID == row.LogicalID, rows)
			if original != nil {
				after, err := os.ReadFile(row.File)
				require.That(t, err == nil && bytes.Equal(original, after), "replacement mutated", err)
			}
		})
	}
}

func TestMissingPiDeletePreservesPendingTurn(t *testing.T) {
	e := queueEdgeFixture(t)
	m := e.warmPi(t, "warm", "warm")
	e.await(t, "pi-create", "bound")
	e.submit(m.Session, e.pi, "held", "/fixture-hold", m.SelectionVersion, "accepted")
	e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy })
	require.NoError(t, os.Remove(m.File))
	refuseMissingPiDelete(t, e.w, proto.SessionsDeleteParams{File: m.File})
	require.That(t, e.w.snapshot(m.Session).Meta.Busy, "delete interrupted the writer")
	// Force aborts only a busy writer of an existing file, never a missing one.
	refuseMissingPiDelete(t, e.w, proto.SessionsDeleteParams{File: m.File, Force: true})
	require.That(t, e.w.snapshot(m.Session).Meta.Busy, "forced delete interrupted the writer")

	// The writer is gone after restart, but its accepted turn is unresolved.
	e.stop()
	restartEdge(t, &e)
	op := e.op("held")
	require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
	_, err := os.Lstat(m.File)
	require.That(t, m.LogicalID != "" && os.IsNotExist(err), m.LogicalID, err)
	refuseMissingPiDelete(t, e.w, proto.SessionsDeleteParams{LogicalID: m.LogicalID})
	rows := discoveryList(e.w).Sessions
	require.That(t, len(rows) == 1 && rows[0].LogicalID == m.LogicalID, rows)
}
