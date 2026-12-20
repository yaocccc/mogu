//go:build linux

package daemon_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func (p *piScenarioRun) setHidden(m proto.SessionMeta, hide bool) proto.SessionMeta {
	p.t.Helper()
	method := proto.MethodSessionsHide
	if !hide {
		method = proto.MethodSessionsRestore
	}
	p.observer.call(method, proto.LogicalRef{LogicalID: m.LogicalID}, nil)
	return p.check(method, func(s proto.Snapshot) bool {
		return s.Meta.Hidden == hide && (hide || s.Meta.Actions.Fork)
	}).Meta
}

func TestPiHiddenMutation(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		for _, action := range []string{"delete", "rename", "replaced", "drift", "shortened"} {
			t.Run(path+"/"+action, func(t *testing.T) {
				p := piScenarioFixture(t, "NewSend", i)
				m := p.setHidden(p.turn("warm", "warm").Meta, true)
				file := p.writerFile()
				before, err := os.ReadFile(file)
				require.NoError(t, err)
				pid, _ := p.piCalls(t)
				require.That(t, pid > 0 && alive(pid) && m.Phase == proto.PhaseLive, m)

				mutate := func() *proto.Error {
					if action == "rename" {
						return p.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "Archived name"}, nil)
					}
					return p.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{ArchivedID: m.LogicalID}, nil)
				}
				if action == "shortened" {
					require.NoError(t, os.WriteFile(filepath.Join(p.root, "shorten-on-exit"), nil, 0600))
					refused := mutate()
					rows := edgeRows(t, file)
					require.That(t, refused != nil && !alive(pid) && len(rows) == 2 && rows[0]["id"] == m.NativeID && rows[1]["type"] == "message", refused, rows)
					return
				}
				if action == "drift" {
					// The activity bridge reports idle and the original file is
					// unchanged, but this writer no longer claims that identity.
					require.NoError(t, os.WriteFile(filepath.Join(p.root, "change-writer"), nil, 0600))
					refused := mutate()
					after, err := os.ReadFile(file)
					require.NoError(t, err)
					require.That(t, refused != nil && bytes.Equal(before, after) && alive(pid), refused)
					return
				}
				if action == "replaced" {
					// A replacement with even the same session header is not the opened file.
					require.NoError(t, os.Rename(file, file+".original"))
					require.NoError(t, os.WriteFile(file, before, 0600))
					require.That(t, mutate() != nil && alive(pid), "deleted a replacement or stopped its writer")
					for _, f := range []string{file, file + ".original"} {
						after, err := os.ReadFile(f)
						require.NoError(t, err)
						require.That(t, bytes.Equal(before, after), f)
					}
					return
				}

				// No foreground work, but the activity bridge still reports busy.
				hold := filepath.Join(p.root, "hold-controller-idle")
				require.NoError(t, os.WriteFile(hold, nil, 0600))
				refused := mutate()
				after, err := os.ReadFile(file)
				require.NoError(t, err)
				require.That(t, refused != nil && bytes.Equal(before, after) && alive(pid), refused)
				require.NoError(t, os.Remove(hold))
				reply := mutate()
				require.That(t, reply == nil && !alive(pid), "idle mutation did not release the writer", reply)
				_, inputs := p.piCalls(t)
				require.That(t, slices.Equal(inputs, []string{"warm"}) && len(p.journal("start")) == 1, inputs)
				if action == "delete" {
					_, err := os.Stat(file)
					require.That(t, os.IsNotExist(err), err)
					p.w.fails(proto.CodeNotFound, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
					return
				}
				rows := edgeRows(t, file)
				after, err = os.ReadFile(file)
				require.NoError(t, err)
				require.That(t, bytes.HasPrefix(after, before) && len(rows) == 4 && rows[3]["type"] == "session_info" && rows[3]["name"] == "Archived name", rows)
				renamed := p.check("renamed", func(s proto.Snapshot) bool { return s.Meta.Name == "Archived name" }).Meta
				require.That(t, renamed.Hidden && renamed.LogicalID == m.LogicalID && renamed.Phase == proto.PhaseCold, renamed)
			})
		}
	}
}

func TestPiHiddenApprovalChangedWriter(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "Dialogs", i)
			p.hold()
			p.emit(`{"type":"extension_ui_request","id":"pending","method":"confirm","title":"Approve?"}`)
			m := p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
			d := m.Dialogs[0]
			p.setHidden(m, true)
			require.NoError(t, os.WriteFile(filepath.Join(p.root, "change-writer"), nil, 0600))
			err := p.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: new(true)}, nil)
			require.That(t, err != nil && len(p.journal("extension_ui_response")) == 0, err)
		})
	}
}

func TestPiHiddenUnselectedApproval(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioDaemon(t, "Dialogs", i)
			f := p.fixture
			f.agent = p.owner.Root
			writeColdPiTitle(t, f, "cold", "prior", "prior")
			q := proto.SessionsListParams{Cwd: p.root, Refresh: true, Indexed: true}
			var logical string
			waitFor(t, 4*time.Second, "cold owner", func() bool {
				rows := callResult[proto.SessionsListResult](p.w, proto.MethodSessionsList, q)
				q.Refresh = false
				if len(rows.Sessions) != 1 {
					return false
				}
				logical = rows.Sessions[0].LogicalID
				return logical != ""
			})
			opened := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logical})
			p.watch(opened.Session.Session)
			m := p.view.Meta
			require.That(t, m.Phase == proto.PhaseCold && m.SelectedRoute == "" && m.Actions.Commands, m)
			p.w.call(proto.MethodSessionCommands, proto.SessionRef{Session: p.h, Target: observedOwner(m)}, nil)
			p.emit(`{"type":"extension_ui_request","id":"unselected","method":"confirm","title":"Approve?"}`)
			m = p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
			d := m.Dialogs[0]
			m = p.setHidden(m, true)
			answer := proto.DialogResponse{Session: p.h, Dialog: d.ID, Confirmed: new(true)}
			missing := p.call(proto.MethodSessionDialog, answer, nil)
			require.That(t, missing != nil && missing.Reason == "stale_binding" && len(p.journal("extension_ui_response")) == 0, d, missing)
			require.That(t, m.BindingEpoch != 0 && d.BindingEpoch == m.BindingEpoch, d, m.BindingEpoch)
			answer.BindingEpoch = &d.BindingEpoch
			p.w.call(proto.MethodSessionDialog, answer, nil)
			waitFor(t, 2*time.Second, "unselected approval", func() bool { return len(p.journal("extension_ui_response")) > 0 })
			replies := p.journal("extension_ui_response")
			require.That(t, len(replies) == 1 && replies[0]["id"] == "unselected" && replies[0]["confirmed"] == true, replies)
		})
	}
}

func TestPiHiddenActions(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path+"/commands", func(t *testing.T) {
			p := piScenarioFixture(t, "Commands", i)
			v := localInput(p.turn("warm", "warm").Meta, p.second, "changed", "switch")
			v.Thinking = "high"
			p.w.call(proto.MethodSessionSubmit, v, nil)
			p.awaitOp("changed", "completed")
			m := p.check("applied", func(s proto.Snapshot) bool {
				return !s.Meta.Busy && s.Meta.Actions.Commands && s.Meta.Actions.CompactInstructions && len(s.Items) == 4
			}).Meta
			// Record all calls across hide and the two rejected requests.
			commands, compacts := len(p.journal("get_commands")), len(p.journal("compact"))
			check := func(m proto.SessionMeta) {
				t.Helper()
				a := m.Actions
				ref := proto.SessionRef{Session: p.h, Target: observedOwner(m)}
				list := p.call(proto.MethodSessionCommands, ref, nil)
				compact := p.call(proto.MethodSessionCompact, proto.CompactParams{Session: p.h, Target: ref.Target, Instructions: "keep exact"}, nil)
				if m.Hidden {
					require.That(t, list != nil && compact != nil && slices.Contains(m.Intents, "next"), m, list, compact)
					require.That(t, !a.Commands && !a.Compact && !a.CompactInstructions && !a.Fork && !a.Dequeue, a)
				} else {
					require.That(t, list == nil && compact == nil && a.Commands && a.Compact && a.CompactInstructions, a, list, compact)
					commands++
					compacts++
				}
				require.That(t, len(p.journal("get_commands")) == commands && len(p.journal("compact")) == compacts, m.Hidden, commands, compacts)
			}
			check(m)
			m = p.setHidden(m, true)
			check(m)
			// A turn can refresh the settings certificate while hidden.
			// On restore a stale negative must not suppress working actions.
			v = localInput(m, p.second, "hidden", "hidden-next")
			v.Thinking = "high"
			p.w.call(proto.MethodSessionSubmit, v, nil)
			p.awaitOp("hidden", "completed")
			m = p.check("hidden again", func(s proto.Snapshot) bool {
				return s.Meta.Hidden && !s.Meta.Busy && slices.Contains(s.Meta.Intents, "next")
			}).Meta
			_, inputs := p.piCalls(t)
			require.That(t, slices.Equal(inputs, []string{"warm", "switch", "hidden-next"}), inputs)
			// Submitting a turn itself discovers the activity bridge via
			// get_commands. Measure restore and the next actions separately.
			commands = len(p.journal("get_commands"))
			check(p.setHidden(m, false))
		})
		t.Run(path+"/transcript", func(t *testing.T) {
			p := piScenarioFixture(t, "Workers", i)
			p.hold()
			p.emit(`{"type":"tool_execution_update","toolName":"worker","toolCallId":"parent","partialResult":{"details":{"kind":"worker-ui","tasks":[{"index":0,"transcript":{"version":1,"id":"` + tLive + `"}}]}}}`)
			m := p.check("worker", func(s proto.Snapshot) bool { _, ok := toolItem(s.Items, "worker"); return ok }).Meta
			m = p.setHidden(m, true)
			out, err := p.w.transcript(proto.WorkerTranscriptParams{Session: p.h, ID: tLive, BindingEpoch: &m.BindingEpoch})
			require.That(t, err != nil && len(out.Items) == 0 && transcriptReads(t, p.root, "") == 0, err, out)
			require.That(t, !m.Actions.WorkerTranscript, m.Actions)
			m = p.setHidden(m, false)
			out, err = p.w.transcript(proto.WorkerTranscriptParams{Session: p.h, ID: tLive, BindingEpoch: &m.BindingEpoch})
			require.That(t, m.Actions.WorkerTranscript && err == nil && len(out.Items) == 1 && transcriptReads(t, p.root, "") == 1, err, out)
		})
	}
}
