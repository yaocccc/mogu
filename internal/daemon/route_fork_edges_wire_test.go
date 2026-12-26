//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func (p *piScenarioRun) noForkChild() {
	p.t.Helper()
	parent := p.writerFile()
	files, err := filepath.Glob(filepath.Join(filepath.Dir(parent), "*.jsonl"))
	require.That(p.t, err == nil && slices.Equal(files, []string{parent}), files, err)
}

func TestPiForkOwnerEdges(t *testing.T) {
	t.Parallel()
	for i, path := range []string{"first", "secondary"} {
		if i == 1 {
			for _, tc := range []struct{ name, reply string }{
				{"aborted", `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"partial"}],"stopReason":"aborted"}}`},
				{"error", `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"partial"}],"stopReason":"error"}}`},
				{"no-assistant", ""},
				{"open-tool", `{"type":"message_end","message":{"role":"assistant","content":[{"type":"toolCall","id":"call","name":"read","arguments":{}}],"stopReason":"toolUse"}}`},
			} {
				t.Run(path+"/idle-"+tc.name, func(t *testing.T) {
					t.Parallel()
					p := piScenarioFixture(t, "Fork", i)
					p.hold()
					parent := p.writerFile()
					rows := edgeRows(t, parent)
					require.That(t, len(rows) == 2, "expected just the header and user", rows)
					count := 1
					if tc.reply != "" {
						p.emit(tc.reply)
						count++
					}
					settled := `{"type":"agent_settled"}`
					if tc.name != "error" {
						settled = `{"type":"agent_settled","aborted":true}`
					}
					p.emit(`{"type":"agent_end"}`, settled)
					items := count
					if tc.name == "error" {
						items++ // The public diagnostic shares the assistant's native entry.
					}
					s := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
						return p.historyReady(s, 1, count) && s.Meta.Actions.Fork && len(s.Items) == items
					})
					require.That(t, s.Items[0].MessageIndex == 1 && s.Items[items-1].MessageIndex == count, s.Items)
					if tc.name == "aborted" || tc.name == "error" {
						require.That(t, s.Items[1].Text == "partial" && s.Items[1].Error == (tc.name == "error"), s.Items)
					} else if tc.name == "open-tool" {
						require.That(t, s.Items[1].ToolID == "call" && !s.Items[1].HasResult, s.Items)
					}
					require.That(t, len(edgeRows(t, parent)) == count+1, "unexpected native tail")
					p.verifyForkEntry(s, 1, s.Items[0].ID, count)

					// Adding another user turns the same selection into an earlier cut.
					op, err := p.submit("later", "next", "later")
					require.That(t, err == nil && op.State == "accepted", err, op)
					p.awaitOp("later", "completed")
					s = p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
						return !s.Meta.Busy && s.Meta.Actions.Fork && len(userIDs(s.Items)) == 2
					})
					files := edgeFileSet(t, filepath.Dir(parent))
					p.w.forkFails(proto.CodeUnavailable, proto.ForkIncompleteReply, p.h, userIDs(s.Items)[0])
					require.That(t, slices.Equal(files, edgeFileSet(t, filepath.Dir(parent))), "refused cut created a child")
					_, sent := p.piCalls(t)
					require.That(t, slices.Equal(sent, []string{"/controller-hold", "later"}), sent)
				})
			}
		}
		t.Run(path+"/short", func(t *testing.T) {
			t.Parallel()
			p := piScenarioFixture(t, "Fork", i)
			p.turn("first", "same")
			s := p.turnAt("second", "same", 3)
			short, _, ok := strings.Cut(s.Items[2].ID, "/")
			require.That(t, ok && short != "", s.Items[2])
			if i == 1 {
				for _, wrong := range []string{"same", "live-3", "2", short + "/99"} {
					p.w.forkFails(proto.CodeUnavailable, proto.ForkNoTurn, p.h, wrong)
				}
			}
			p.noForkChild()
			p.verifyForkEntry(s, 2, short, 4)
		})
		t.Run(path+"/hidden", func(t *testing.T) {
			t.Parallel()
			p := piScenarioFixture(t, "Fork", i)
			s := p.turn("first", "private")
			ref := proto.LogicalRef{LogicalID: s.Meta.LogicalID}
			p.observer.call(proto.MethodSessionsHide, ref, nil)
			hidden := p.check("hidden", func(s proto.Snapshot) bool { return s.Meta.Hidden })
			require.That(t, len(hidden.Items) == 2 && hidden.Items[0].Text == "private", hidden.Meta)
			if hidden.Meta.Actions.Fork {
				t.Error("hidden parent still advertises fork")
			}
			reads := len(p.journal("get_entries"))
			_, err := p.w.fork(p.h, s.Items[0].ID)
			if err == nil || err.Code != proto.CodeUnavailable || len(p.journal("get_entries")) != reads {
				t.Error("hidden fork reached the writer", err)
			}
			p.noForkChild()
			p.observer.call(proto.MethodSessionsRestore, ref, nil)
			s = p.check("restored", func(s proto.Snapshot) bool { return !s.Meta.Hidden && s.Meta.Actions.Fork })
			p.verifyFork(s, 1)
		})
	}
}

func TestPiForkAmbiguousShortEntry(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "Fork", 1)
	s := p.turn("first", "same")
	p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
	for _, w := range []*wire{p.observer, p.w} {
		w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: p.h}, nil)
	}
	// Two distinct native users now share the same displayed short prefix.
	appendNativeFixture(t, p.writerFile(), `{"type":"message","id":"e0/other","parentId":"e1","message":{"role":"user","content":"same"}}
{"type":"message","id":"reply","parentId":"e0/other","message":{"role":"assistant","content":"done","stopReason":"stop"}}
`)
	m := coldEdge(t, p.edgeFixture, s.Meta.LogicalID)
	p.watch(m.Session)
	s = p.w.snapshot(p.h)
	require.That(t, slices.Equal(userIDs(s.Items), []string{"e0/0", "e0/other/0"}), s.Items)
	p.w.forkFails(proto.CodeUnavailable, proto.ForkNoTurn, p.h, "e0")
	p.noForkChild()
	p.verifyFork(s, 2)
}

func TestPiForkHideDuringRead(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "Fork", 1)
	s := p.turn("first", "private")
	// Hold the fake's get_entries response until hide has been acknowledged.
	gate := filepath.Join(p.root, "entries-noise")
	require.NoError(t, syscall.Mkfifo(gate, 0600))
	id := p.w.send(proto.MethodSessionFork, proto.SessionForkParams{Session: p.h, Entry: s.Items[0].ID})
	var release *os.File
	waitFor(t, 3*time.Second, "fork reading native history", func() bool {
		var err error
		release, err = os.OpenFile(gate, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		return err == nil
	})
	p.observer.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: s.Meta.LogicalID}, nil)
	require.NoError(t, release.Close())
	err := p.w.wait(id, nil)
	p.noForkChild()
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.ForkChanged, err)
}
