//go:build linux

package daemon_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiMutationDuringWriterCleanup(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			m := p.turn("warm", "warm").Meta
			file := p.writerFile()
			p.stop()
			restartEdge(t, &p.edgeFixture)
			before, err := os.ReadFile(file)
			require.NoError(t, err)
			release := daemon.HoldWriterCleanup(t, p.s, p.owner.ID)
			rename := proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "After cleanup"}
			remove := proto.SessionsDeleteParams{LogicalID: m.LogicalID}
			if i == 0 {
				rename.LogicalID, rename.File = "", m.File
				remove.LogicalID, remove.File = "", m.File
			}
			n := p.call(proto.MethodSessionsRename, rename, nil)
			d := p.call(proto.MethodSessionsDelete, remove, nil)
			after, err := os.ReadFile(file)
			require.That(t, n != nil && d != nil && err == nil && bytes.Equal(before, after), n, d, err)
			release()
			p.w.call(proto.MethodSessionsRename, rename, nil)
			p.w.call(proto.MethodSessionsDelete, remove, nil)
			_, err = os.Stat(file)
			require.That(t, os.IsNotExist(err), err)
		})
	}
}

func TestPiMutationAfterFailedCleanup(t *testing.T) {
	p := piScenarioFixture(t, "NewSend", 0)
	m := p.turn("warm", "warm").Meta
	before, err := os.ReadFile(m.File)
	require.NoError(t, err)
	p.emit(`{"type":"fixture_exit","mode":"shell"}`)
	p.check("exit not confirmed", func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseFailed })
	ref := proto.SessionRef{Session: p.h}
	p.observer.call(proto.MethodSessionUnsubscribe, ref, nil)
	p.w.call(proto.MethodSessionUnsubscribe, ref, nil)
	p.w.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, ref)
	n := p.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "unsafe"}, nil)
	d := p.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: m.File}, nil)
	after, err := os.ReadFile(m.File)
	require.That(t, n != nil && d != nil && err == nil && bytes.Equal(before, after), n, d, err)
	require.NoError(t, os.Remove(m.File))
	missing := p.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: m.LogicalID}, nil)
	require.That(t, missing != nil, "missing file cleared an unresolved cleanup")
}

func TestPiHiddenApprovalShortened(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "Dialogs", i)
			p.turn("warm", "warm")
			p.hold()
			p.emit(`{"type":"extension_ui_request","id":"pending","method":"confirm","title":"Approve?"}`)
			m := p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
			d := m.Dialogs[0]
			p.setHidden(m, true)
			file := p.writerFile()
			before, e := os.ReadFile(file)
			require.NoError(t, e)
			rows := bytes.SplitAfterN(before, []byte{'\n'}, 3)
			require.That(t, len(rows) == 3 && len(rows[2]) > 0)
			require.NoError(t, os.Truncate(file, int64(len(before)-len(rows[2]))))
			err := p.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: new(true)}, nil)
			require.That(t, err != nil && len(p.journal("extension_ui_response")) == 0, err)
		})
	}
}

func TestPiDormantOwnerShortened(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		for _, stage := range []string{"closed", "reopened", "renamed"} {
			t.Run(path+"/"+stage, func(t *testing.T) {
				p := piScenarioFixture(t, "NewSend", i)
				m := p.turn("warm", "warm").Meta
				file := p.writerFile()
				p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
				p.check("closed", func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
				p.setHidden(m, true)
				switch stage {
				case "reopened":
					ref := proto.SessionRef{Session: p.h}
					p.observer.call(proto.MethodSessionUnsubscribe, ref, nil)
					p.w.call(proto.MethodSessionUnsubscribe, ref, nil)
					o := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
					require.That(t, o.Session.Session != p.h && o.Session.Hidden, o)
					p.watch(o.Session.Session)
				case "renamed":
					p.w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "legitimate"}, nil)
				}
				// Drop just the last known entry, leaving a valid native prefix.
				b, err := os.ReadFile(file)
				require.NoError(t, err)
				require.That(t, bytes.Count(b, []byte{'\n'}) >= 3 && b[len(b)-1] == '\n')
				end := bytes.LastIndexByte(b[:len(b)-1], '\n') + 1
				require.That(t, end > 0 && end < len(b)-1)
				require.NoError(t, os.Truncate(file, int64(end)))
				n := p.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "unsafe"}, nil)
				d := p.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{ArchivedID: m.LogicalID}, nil)
				after, err := os.ReadFile(file)
				require.That(t, n != nil && d != nil && err == nil && bytes.Equal(b[:end], after), n, d, err)
			})
		}
	}
}

func TestPiVisibleOwnerMutation(t *testing.T) {
	for _, path := range []string{"direct-file", "direct-logical", "controller-logical"} {
		for _, action := range []string{"rename", "delete"} {
			for _, scenario := range []string{"control", "drift", "shortened", "exit"} {
				// A live direct rename goes through Pi without closing it.
				if scenario == "exit" && action == "rename" && path != "controller-logical" {
					continue
				}
				t.Run(path+"/"+action+"/"+scenario, func(t *testing.T) {
					visibleOwnerMutation(t, path, action, scenario)
				})
			}
		}
	}
}

func visibleOwnerMutation(t *testing.T, path, action, scenario string) {
	index := 0
	if path == "controller-logical" {
		index = 1
	}
	p := piScenarioFixture(t, "NewSend", index)
	m := p.turn("warm", "warm").Meta
	file := p.writerFile()
	pid, _ := p.piCalls(t)
	require.That(t, !m.Hidden && m.Phase == proto.PhaseLive && m.LogicalID != "" && pid > 0 && alive(pid), m)
	before, err := os.ReadFile(file)
	require.NoError(t, err)
	// Retain the original inode so even an erroneous unlink cannot hide
	// whether the exit hook ran and exactly which bytes it left.
	original, err := os.Open(file)
	require.NoError(t, err)
	defer original.Close()
	selected, err := original.Stat()
	require.NoError(t, err)
	// The fixture persists a header, a user and an assistant. Both truncations
	// keep a valid, byte-for-byte header and user on the original inode.
	lines := bytes.SplitAfterN(before, []byte{'\n'}, 3)
	require.That(t, len(lines) == 3 && len(lines[2]) > 0, len(lines))
	prefix := before[:len(before)-len(lines[2])]

	id, public := m.LogicalID, ""
	if path == "direct-file" {
		require.That(t, m.File == file, m.File, file)
		id, public = "", m.File
	}
	const name = "Visible name"
	mutate := func() *proto.Error {
		if action == "rename" {
			return p.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: public, LogicalID: id, Name: name}, nil)
		}
		return p.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: public, LogicalID: id}, nil)
	}

	switch scenario {
	case "control", "shortened":
		// Give the daemon the intact file to inspect before a refused request.
		hold := filepath.Join(p.root, "hold-controller-idle")
		require.NoError(t, os.WriteFile(hold, nil, 0600))
		refused := mutate()
		t.Logf("held activity: error=%s", stringify(refused))
		_, err := os.Stat(filepath.Join(p.root, "controller-idle-probed"))
		require.NoError(t, err)
		after, err := os.ReadFile(file)
		require.NoError(t, err)
		require.That(t, refused != nil && refused.Code == proto.CodeBusy && alive(pid) && bytes.Equal(after, before) && len(p.journal("set_session_name")) == 0, refused)
		require.NoError(t, os.Remove(hold))
		if scenario == "shortened" {
			require.NoError(t, os.Truncate(file, int64(len(prefix))))
		}
	case "drift":
		require.NoError(t, os.WriteFile(filepath.Join(p.root, "change-writer"), nil, 0600))
	case "exit":
		require.NoError(t, os.WriteFile(filepath.Join(p.root, "shorten-on-exit"), nil, 0600))
	}

	wire := filepath.Join(p.root, "wire.jsonl")
	start := len(edgeRows(t, wire))
	reply := mutate()
	var journal []any
	for _, r := range edgeRows(t, wire)[start:] {
		if cmd, ok := r["command"].(map[string]any); ok {
			journal = append(journal, cmd["type"])
		} else if r["kind"] == "exit" {
			journal = append(journal, "exit")
		}
	}
	names := p.journal("set_session_name")
	after, err := io.ReadAll(original)
	require.NoError(t, err)
	st, statErr := os.Lstat(file)
	same := statErr == nil && os.SameFile(selected, st)
	live := alive(pid)
	t.Logf("%s/%s/%s error=%s journal=%v set_session_name=%d pid=%d live=%t", path, action, scenario, stringify(reply), journal, len(names), pid, live)
	t.Logf("sameInode=%t missing=%t bytes=%d->%d fullPrefix=%t userPrefix=%t exactUserPrefix=%t appendedName=%t",
		same, os.IsNotExist(statErr), len(before), len(after), bytes.HasPrefix(after, before), bytes.HasPrefix(after, prefix),
		bytes.Equal(after, prefix), bytes.Contains(after, []byte(name)))
	_, inputs := p.piCalls(t)
	require.That(t, len(p.journal("start")) == 1 && slices.Equal(inputs, []string{"warm"}), inputs)
	if scenario != "control" {
		want := prefix
		if scenario == "drift" {
			want = before
		}
		if reply == nil || len(names) != 0 {
			t.Errorf("expected refusal without set_session_name, got error=%s commands=%d", stringify(reply), len(names))
		}
		if live != (scenario != "exit") || slices.Contains(journal, any("exit")) != (scenario == "exit") {
			t.Errorf("unexpected writer lifetime: pid=%d live=%t journal=%v", pid, live, journal)
		}
		require.That(t, same && bytes.Equal(after, want), "selected file removed or modified", statErr)
		if scenario == "exit" {
			require.That(t, mutate() != nil, "retry accepted a shorter file after writer exit")
			again, err := os.ReadFile(file)
			require.That(t, err == nil && bytes.Equal(again, prefix), err)
		}
		return
	}
	require.That(t, reply == nil, reply)
	if action == "delete" {
		require.That(t, !live && len(names) == 0 && os.IsNotExist(statErr), statErr)
		return
	}
	require.NoError(t, statErr)
	rows := edgeRows(t, file)
	require.That(t, same && bytes.HasPrefix(after, before) && len(rows) == 4 && rows[3]["type"] == "session_info" && rows[3]["name"] == name, rows)
	if index == 0 {
		require.That(t, live && len(names) == 1 && names[0]["name"] == name, names)
		p.check("rename published", func(s proto.Snapshot) bool { return s.Meta.Name == name })
		waitFor(t, 3*time.Second, "rename refresh drained", func() bool { return p.s.SessionRefreshIdle(p.h) })
	} else {
		require.That(t, !live && len(names) == 0, names)
	}
}
