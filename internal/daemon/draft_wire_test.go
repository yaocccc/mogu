//go:build linux

package daemon_test

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDraftRequiresSavedSelection(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		for _, leaf := range []string{"settings", "user", "unsaved"} {
			t.Run(path+"/"+leaf, func(t *testing.T) {
				t.Setenv("MOGU_TEST_DRAFT_LEAF", leaf)
				p := piScenarioFixture(t, "NewSend", i)
				info := p.view.Meta
				op := p.op("create")
				require.That(t, op.LogicalID == info.LogicalID, op)
				if leaf == "user" {
					require.That(t, op.State == "bound" && !info.ReadOnly && info.Source == p.owner.ID, op, info)
					return
				}
				require.That(t, op.State == "creating" && info.ReadOnly && info.Source == "", op, info)
				err := p.observer.wait(p.observer.send(proto.MethodSessionSubmit, localInput(info, p.pi, "other", "no")), nil)
				require.That(t, err != nil && err.Reason == "identity_pending", err)
				_, prompts := p.piCalls(t)
				require.That(t, len(prompts) == 0, prompts)
			})
		}
	}
}

func TestPiDraftPrivateActions(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			m := p.view.Meta
			file := p.writerFile()
			before, err := os.ReadFile(file)
			require.NoError(t, err)
			// A logical id in a draft snapshot is not a public history alias.
			for _, tc := range []struct {
				method string
				params any
			}{
				{proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID}},
				{proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "other"}},
				{proto.MethodSessionsHide, proto.LogicalRef{LogicalID: m.LogicalID}},
				{proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: m.LogicalID}},
				{proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: p.h, RouteID: p.second, ExpectedSelectionVersion: &m.SelectionVersion}},
				{proto.MethodSessionSubmit, localInput(m, p.pi, "unauthorized", "not the creator")},
				{proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h, Force: true}},
			} {
				e := p.observer.wait(p.observer.send(tc.method, tc.params), nil)
				if e == nil || e.Code != proto.CodeUnavailable || e.Reason != "identity_pending" {
					t.Errorf("%s: expected identity_pending, got %v", tc.method, e)
				}
			}
			p.observer.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: "unauthorized"})
			after, err := os.ReadFile(file)
			require.NoError(t, err)
			_, prompts := p.piCalls(t)
			current := p.w.snapshot(p.h).Meta
			require.That(t, len(prompts) == 0 && bytes.Equal(before, after) && !current.Hidden && current.Name != "other" &&
				current.SelectionVersion == m.SelectionVersion && current.Phase == proto.PhaseLive, prompts, current)
		})
	}
}

func TestPiDraftFSFiles(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			require.That(t, p.op("create").State == "creating", p.view.Meta)
			q := proto.FSFilesParams{Session: p.h, Query: "wire.jsonl", Limit: 1}
			err := p.observer.wait(p.observer.send(proto.MethodFSFiles, q), nil)
			require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "identity_pending", err)
			if i != 0 {
				// A secondary draft has no primary file alias.
				err = p.w.wait(p.w.send(proto.MethodFSFiles, q), nil)
				require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "read_only", err)
				return
			}
			files := callResult[proto.FSFilesResult](p.w, proto.MethodFSFiles, q)
			require.That(t, slices.Equal(files.Files, []string{"wire.jsonl"}), files)
		})
	}
}

func TestPiDraftDisconnect(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			m := p.view.Meta
			v := proto.SessionNewParams{Cwd: p.root, CreationID: "create", RouteID: p.pi}
			before := callResult[proto.SessionOpened](p.observer, proto.MethodSessionNew, v).Session
			require.That(t, before.Session == p.h && before.ReadOnly, before)
			require.NoError(t, p.w.c.CloseNow())
			// Replaying the *same* successful creation from the same device
			// may reclaim it after disconnect, never launch another writer.
			waitFor(t, 3*time.Second, "creator disconnect", func() bool {
				info := callResult[proto.SessionOpened](p.observer, proto.MethodSessionNew, v).Session
				require.That(t, info.Session == p.h && info.NativeID == m.NativeID && info.LogicalID == m.LogicalID, info)
				return !info.ReadOnly
			})
			p.w = p.observer
			p.submitCompleted(t, p.h, p.pi, "after-reconnect", "first turn", m.SelectionVersion)
			p.await(t, "create", "bound")
			_, inputs := p.piCalls(t)
			require.That(t, slices.Equal(inputs, []string{"first turn"}) && len(p.journal("start")) == 1, inputs)
		})
	}
}

// A durably accepted first send can precede both the first stream event
// and a user entry. Only a verified, stopped writer can settle that tail.
func TestPiStoppedDraftReceipt(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			file := p.writerFile()
			header, err := os.ReadFile(file)
			require.NoError(t, err)
			in, e := p.submit("late", "next", "/controller-late-start")
			require.That(t, e == nil && in.State == "accepted" && in.NativeReceipt == "", e, in)
			// Mere acceptance is not permission for another peer to write.
			priv := p.observer.snapshot(p.h).Meta
			require.That(t, priv.ReadOnly && priv.Source == "" && p.op("create").State == "creating", priv)
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h, Force: true}, nil)
			saved := p.op("create")
			require.That(t, saved.LogicalID == priv.LogicalID && saved.State == "bound", saved)
			stopped := p.awaitOp("late", "failed")
			require.That(t, stopped.Seq > in.Seq && stopped.Reason == "interrupted" && stopped.NativeReceipt == "", stopped)
			v := proto.SessionNewParams{Cwd: p.root, CreationID: "create", RouteID: p.pi}
			same := callResult[proto.SessionOpened](p.w, proto.MethodSessionNew, v).Session
			require.That(t, same.Phase == proto.PhaseCold && same.NativeID == priv.NativeID && same.LogicalID == priv.LogicalID, same)
			other := callResult[proto.SessionOpened](p.observer, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: priv.LogicalID}).Session
			require.That(t, !other.ReadOnly && other.Session == same.Session && other.NativeID == priv.NativeID && other.Source == p.owner.ID, other)
			after, err := os.ReadFile(file)
			require.NoError(t, err)
			_, sent := p.piCalls(t)
			require.That(t, bytes.Equal(header, after) && slices.Equal(sent, []string{"/controller-late-start"}) &&
				len(p.journal("start")) == 1, sent)
		})
	}
}

func TestPiDraftUnconfirmedExit(t *testing.T) {
	for _, mode := range []string{"shell", "last-write"} {
		t.Run(mode, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", 0)
			file := p.writerFile()
			p.emit(`{"type":"fixture_exit","mode":"` + mode + `"}`)
			for {
				patch := readWireEvent[proto.Patch](p.observer, proto.EventSessionPatch)
				if patch.Session == p.h && patch.Meta != nil && patch.Meta.Phase == proto.PhaseFailed {
					require.That(t, patch.Meta.Error != "", "launcher exit was not reported")
					break
				}
			}
			p.stop()
			saved, err := os.ReadFile(file)
			require.NoError(t, err)
			require.That(t, bytes.Contains(saved, []byte("late user entry")) == (mode == "last-write"))
			idx, err := catalog.Open(p.cfg.StateDir, backend.IndexFormat())
			require.NoError(t, err)
			defer idx.Close()
			op, err := idx.Operation(t.Context(), "create")
			require.That(t, err == nil && (op.State == "creating" || op.State == "create_unknown"), op, err)
			_, err = idx.CurrentMember(t.Context(), op.LogicalID)
			require.That(t, errors.Is(err, sql.ErrNoRows), "used an unconfirmed shutdown as history proof", err)
		})
	}
}

func TestPiDiscardEmptyDraft(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		for _, closeHandle := range []bool{false, true} {
			name := "shutdown"
			if closeHandle {
				name = "close"
			}
			t.Run(path+"/"+name, func(t *testing.T) {
				t.Setenv("MOGU_TEST_PI_SETTINGS", "1")
				p := piScenarioFixture(t, "NewSend", i)
				file := p.writerFile()
				if closeHandle {
					p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
					p.await(t, "create", "discarded_empty")
				}
				p.stop()
				_, err := os.Stat(file)
				require.That(t, errors.Is(err, os.ErrNotExist), "the selected empty shell was not removed", err)
				f, _ := recoveryDaemon(t, p.cfg)
				w := recoveryPeer(t, f)
				saved := callResult[proto.OperationStatus](w, proto.MethodOperationsGet, proto.OperationRef{OperationID: "create"})
				require.That(t, saved.State == "discarded_empty" && saved.LogicalID == p.view.Meta.LogicalID, saved)
				w.fails(proto.CodeUnavailable, proto.MethodSessionNew, proto.SessionNewParams{Cwd: p.root, CreationID: "create", RouteID: p.pi})
				require.That(t, len(p.journal("start")) == 1, "empty create replay started a second writer")
			})
		}
	}
}
