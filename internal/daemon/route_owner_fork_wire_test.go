//go:build linux

package daemon_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Check the actual child and its public open target, regardless of how
// this owner represents a file alias in the fork response.
func (p *parityRun) verifyFork(s proto.Snapshot, turn int) (proto.SessionForked, string) {
	p.t.Helper()
	return p.verifyForkEntry(s, turn, s.Items[2*(turn-1)].ID, 2*turn)
}

func (p *parityRun) verifyForkEntry(s proto.Snapshot, turn int, entry string, count int) (proto.SessionForked, string) {
	t := p.t
	t.Helper()
	m, selected := s.Meta, s.Items[2*(turn-1)]
	require.That(t, selected.Role == "user" && selected.ID != "", selected)
	parent := p.writerFile()
	pattern := filepath.Join(filepath.Dir(parent), "*.jsonl")
	old, err := filepath.Glob(pattern)
	require.NoError(t, err)
	before, err := os.ReadFile(parent)
	require.NoError(t, err)
	starts := len(p.journal("start"))
	_, prompts := p.piCalls(t)
	var fork proto.SessionForked
	e := p.call(proto.MethodSessionFork, proto.SessionForkParams{Session: p.h, Entry: entry, Target: observedOwner(m)}, &fork)
	require.That(t, e == nil && fork.NativeID != "" && fork.NativeID != m.NativeID && fork.Turn == turn && fork.Cwd == p.root, e, fork)
	after, err := os.ReadFile(parent)
	require.NoError(t, err)
	files, err := filepath.Glob(pattern)
	require.NoError(t, err)
	added := slices.DeleteFunc(files, func(f string) bool { return slices.Contains(old, f) })
	require.That(t, bytes.Equal(before, after) && len(added) == 1 && starts == len(p.journal("start")), "wrong fork effects", added)
	_, sent := p.piCalls(t)
	require.That(t, slices.Equal(prompts, sent), "fork replayed input", prompts, sent)
	path := added[0]
	head, _ := readFork(t, path)
	src, child := edgeRows(t, parent), edgeRows(t, path)
	origin, _ := child[0]["piGouiFork"].(map[string]any)
	require.That(t, len(src) > count && len(child) == count+2 && head.ID == fork.NativeID &&
		head.ParentSession == parent && head.Fork.SourceID == m.NativeID && head.Fork.UserEntryID == src[2*turn-1]["id"] &&
		head.Fork.Version == 1 && origin["cutoffEntryId"] == src[count]["id"] && child[count+1]["parentId"] == src[count]["id"] &&
		head.Fork.Turn == turn && stringify(src[1:count+1]) == stringify(child[1:count+1]) &&
		child[count+1]["type"] == "session_info" && child[count+1]["name"] == fork.Name && fork.Name != "",
		"wrong native fork prefix or provenance", head, fork)
	if p.owner.ID == p.cfg.BackendConfigs[0].ID {
		require.That(t, fork.File == path && fork.ParentFile == parent && fork.LogicalID == "", fork)
	} else {
		require.That(t, fork.File == "" && fork.ParentFile == "" && fork.LogicalID != "" && fork.LogicalID != m.LogicalID &&
			fork.ParentLogicalID == m.LogicalID, "wrong logical owner or secondary path exposed", fork)
	}
	return fork, path
}

func TestPiDisplayedForkWire(t *testing.T) {
	for i, path := range []string{"direct", "controller"} {
		for _, live := range []bool{false, true} {
			mode := "cold"
			if live {
				mode = "later-stream"
			}
			t.Run(path+"/"+mode, func(t *testing.T) {
				p := parityFixture(t, "Fork", i)
				p.turn("first", "same")
				s := p.turnAt("second", "same", 3, "live-3/0")
				parent := p.writerFile()
				if live {
					p.hold()
					s = p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy && len(userIDs(s.Items)) == 3 })
					ids := userIDs(s.Items)
					p.w.forkFails(proto.CodeUnavailable, proto.ForkBusyTurn, p.h, ids[2])
					short, _, _ := strings.Cut(ids[2], "/")
					p.w.forkFails(proto.CodeUnavailable, proto.ForkBusyTurn, p.h, short)
				} else {
					p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
					for _, w := range []*wire{p.observer, p.w} {
						w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: p.h}, nil)
					}
					o := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: s.Meta.LogicalID})
					require.That(t, o.Session.Session != p.h && o.Session.Phase == proto.PhaseCold, o)
					p.watch(o.Session.Session)
					s = p.w.snapshot(p.h)
				}
				require.That(t, len(s.Items) >= 4 && s.Items[0].Text == s.Items[2].Text && s.Items[0].ID != s.Items[2].ID)
				p.w.forkFails(proto.CodeUnavailable, proto.ForkNoTurn, p.h, s.Items[1].ID)
				files, err := filepath.Glob(filepath.Join(filepath.Dir(parent), "*.jsonl"))
				require.That(t, err == nil && slices.Equal(files, []string{parent}), files, err)
				// Staging another choice does not change the displayed owner.
				p.pick(p.h, p.second, s.Meta.SelectionVersion)
				s = p.w.snapshot(p.h)
				fork, _ := p.verifyFork(s, 2)
				o := callResult[proto.SessionOpened](p.observer, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: fork.LogicalID, File: fork.File})
				child := p.observer.snapshot(o.Session.Session)
				_, sent := p.piCalls(t)
				require.That(t, child.Meta.Session != p.h && child.Meta.Phase == proto.PhaseCold && child.Meta.NativeID == fork.NativeID &&
					child.Meta.Source == p.owner.ID && child.Meta.LogicalID != "" && child.Meta.LogicalID != s.Meta.LogicalID && len(child.Items) == 4 &&
					child.Items[0].Text == "same" && child.Items[2].Text == "same" && len(p.journal("start")) == 1, child.Meta, len(child.Items), sent)
				require.That(t, child.Meta.ParentLogicalID == s.Meta.LogicalID && !child.Meta.ReadOnly && child.Meta.Availability == "available",
					"child lost its owner, parent or write access on first open", child.Meta)
				again := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: child.Meta.LogicalID}).Session
				require.That(t, again.Session == child.Meta.Session && again.ParentLogicalID == s.Meta.LogicalID && again.NativeID == fork.NativeID, again)
				if live {
					require.That(t, slices.Equal(sent, []string{"same", "same", "/controller-hold"}), sent)
				} else {
					require.That(t, slices.Equal(sent, []string{"same", "same"}), sent)
				}
			})
		}
	}
}
