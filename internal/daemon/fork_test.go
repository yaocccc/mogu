//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func userIDs(items []view.Item) []string {
	var out []string
	for _, it := range items {
		if it.Role == "user" {
			out = append(out, it.ID)
		}
	}
	return out
}

// usersUntil waits until the session shows n user messages.
func usersUntil(w *wire, session string, n int, extra func(proto.Snapshot) bool) []string {
	w.t.Helper()
	s := w.until(session, 8*time.Second, func(s proto.Snapshot) bool {
		return len(userIDs(s.Items)) == n && (extra == nil || extra(s))
	})
	return userIDs(s.Items)
}

func (w *wire) fork(session, entry string) (proto.SessionForked, *proto.Error) {
	w.t.Helper()
	var v proto.SessionForked
	e := w.wait(w.send(proto.MethodSessionFork, proto.SessionForkParams{Session: session, Entry: entry}), &v)
	return v, e
}

func (w *wire) forkFails(code, reason, session, entry string) {
	w.t.Helper()
	_, e := w.fork(session, entry)
	require.Thatf(w.t, e != nil && e.Code == code && e.Reason == reason, "fork %s: got %+v, want %s/%s", entry, e, code, reason)
}

func (w *wire) forked(session, entry string) proto.SessionForked {
	w.t.Helper()
	v, e := w.fork(session, entry)
	require.Thatf(w.t, e == nil, "fork %s: %+v", entry, e)
	return v
}

type forkHeader struct {
	Type, ID, Cwd, ParentSession string
	Fork                         struct {
		Version                            int
		SourceID, UserEntryID, CutoffEntry string
		Turn                               int
	} `json:"moguFork"`
}

func readFork(t *testing.T, file string) (forkHeader, string) {
	t.Helper()
	st, err := os.Stat(file)
	require.NoError(t, err)
	require.Thatf(t, st.Mode().Perm() == 0o600, "fork mode %v", st.Mode())
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	first, _, _ := bytes.Cut(b, []byte("\n"))
	var h forkHeader
	require.NoError(t, json.Unmarshal(first, &h))
	return h, string(b)
}

func (w *wire) forkSource(prompts ...string) proto.SessionInfo {
	w.t.Helper()
	i := w.create()
	w.snapshot(i.Session)
	for n, text := range prompts {
		w.turn(i, text)
		usersUntil(w, i.Session, n+2, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	}
	return i
}

func TestForkLiveAndCold(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connect(t), f.connect(t)
	i := a.forkSource("FORK_TURN_TWO", "FORK_TURN_THREE")
	users := usersUntil(a, i.Session, 3, func(s proto.Snapshot) bool {
		// Six seed entries and one prompt/reply precede the final user.
		return !s.Meta.Busy && userIDs(s.Items)[2] == "e8/0"
	})
	source, err := os.ReadFile(i.File)
	require.NoError(t, err)
	before := starts(t, f.root)
	b.call(proto.MethodDaemonInfo, nil, nil)
	b.events = nil

	// Bad addresses.
	a.fails(proto.CodeBadRequest, proto.MethodSessionFork, proto.SessionForkParams{Session: i.Session})
	a.fails(proto.CodeNotFound, proto.MethodSessionFork, proto.SessionForkParams{Session: "missing", Entry: users[1]})
	a.forkFails(proto.CodeUnavailable, proto.ForkNoTurn, i.Session, "nope/0")

	v := a.forked(i.Session, users[1])
	require.Thatf(t, v.Turn == 2 && v.ParentFile == i.File && filepath.Dir(v.File) == filepath.Dir(i.File) && v.File != i.File &&
		strings.HasPrefix(v.Name, "[1]") && v.Cwd != "" && v.NativeID != "", "%+v", v)
	h, body := readFork(t, v.File)
	selected, _, _ := strings.Cut(users[1], "/")
	require.Thatf(t, h.Type == "session" && h.ID == v.NativeID && h.ParentSession == i.File &&
		h.Fork.Version == 1 && h.Fork.SourceID == i.NativeID && h.Fork.UserEntryID != "" && h.Fork.Turn == 2,
		"header %+v; native %q selected %q file %q", h, i.NativeID, selected, i.File)
	require.Thatf(t, strings.Contains(body, "FORK_TURN_TWO") && strings.Contains(body, "Fixture prompt completed") && !strings.Contains(body, "FORK_TURN_THREE"), "fork content:\n%s", body)
	// Every client learns about it; the list nests it under its source.
	for !hasEvent(b.events, proto.EventSessionsChanged) {
		b.read()
	}
	var forkID string
	waitFor(t, 8*time.Second, "indexed fork under its source", func() bool {
		list := callResult[proto.SessionsListResult](b, proto.MethodSessionsList, proto.SessionsListParams{})
		for _, s := range list.Sessions {
			if s.File == v.File && s.ParentLogicalID == i.LogicalID && s.Name == v.Name {
				forkID = s.LogicalID
				return forkID != "" && forkID != i.LogicalID
			}
		}
		return false
	})
	// Repeated forks never reuse a name; a bare entry id works too.
	again := a.forked(i.Session, selected)
	require.Thatf(t, again.File != v.File && strings.HasPrefix(again.Name, "[2]"), "%+v after %+v", again, v)
	// An idle session can be forked through its last turn.
	last := a.forked(i.Session, users[2])
	require.Thatf(t, last.Turn == 3, "%+v", last)
	after, _ := os.ReadFile(i.File)
	require.That(t, bytes.Equal(after, source), "source file changed")
	require.That(t, starts(t, f.root) == before, "fork started Pi")

	// The fork is an ordinary session: it opens cold and takes a prompt.
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: forkID})
	s := a.snapshot(opened.Session.Session)
	require.Thatf(t, opened.Session.Phase == proto.PhaseCold && strings.Contains(stringify(s.Items), "FORK_TURN_TWO"), "%+v", opened.Session)
	// The newly discovered fork has no saved selection. Use the source tab's route.
	q := submitParams(opened.Session, "AFTER_FORK")
	q.LocalRoute, q.RouteID = true, i.SelectedRoute
	op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, q)
	require.That(t, op.OperationID == q.OperationID && op.State == "accepted", op)
	usersUntil(a, opened.Session.Session, 3, func(s proto.Snapshot) bool { return !s.Meta.Busy })

	// Cold source: read directly from the selected file, no Pi started.
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}, &opened)
	ref := opened.Session.Session
	cold := usersUntil(a, ref, 3, nil)
	before = starts(t, f.root)
	c := a.forked(ref, cold[0])
	require.Thatf(t, c.Turn == 1 && strings.HasPrefix(c.Name, "["), "%+v", c)
	require.That(t, starts(t, f.root) == before, "cold fork started Pi")
	// An unreadable source fails plainly.
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}, &opened)
	require.NoError(t, os.Chmod(i.File, 0))
	t.Cleanup(func() { _ = os.Chmod(i.File, 0o600) })
	a.forkFails(proto.CodeUnavailable, proto.ForkFailed, opened.Session.Session, cold[0])
}

// While a turn streams, earlier turns can be forked; the running one cannot.
func TestForkWhileRunning(t *testing.T) {
	a := setup(t, 0).connect(t)
	i := a.forkSource("FORK_EARLIER")
	usersUntil(a, i.Session, 2, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	a.turn(i, "/mogu-slow")
	users := usersUntil(a, i.Session, 3, func(s proto.Snapshot) bool { return s.Meta.Busy && strings.Contains(stringify(s.Items), "slow1") })
	a.forkFails(proto.CodeUnavailable, proto.ForkBusyTurn, i.Session, users[2])
	v := a.forked(i.Session, users[1])
	_, body := readFork(t, v.File)
	require.Thatf(t, strings.Contains(body, "FORK_EARLIER") && !strings.Contains(body, "/mogu-slow") && !strings.Contains(body, "slow1"), "fork content:\n%s", body)
	require.That(t, a.snapshot(i.Session).Meta.Busy, "fork interrupted the run")
	a.forked(i.Session, users[0])
	a.call(proto.MethodSessionAbort, proto.SessionRef{Session: i.Session}, nil)
}

// A reply that stopped at an unanswered tool call is not a forkable turn.
func TestForkIncompleteReply(t *testing.T) {
	a := setup(t, 0).connect(t)
	i := a.forkSource("/mogu-incomplete")
	usersUntil(a, i.Session, 2, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	a.turn(i, "FORK_NEXT")
	users := usersUntil(a, i.Session, 3, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	a.forkFails(proto.CodeUnavailable, proto.ForkIncompleteReply, i.Session, users[1])
	a.forked(i.Session, users[0])
}

// The history shown when choosing must still be the history on disk.
func TestForkRejectsChangedHistory(t *testing.T) {
	a := setup(t, 0).connect(t)
	i := a.forkSource("FORK_TURN_TWO", "FORK_TURN_THREE")
	usersUntil(a, i.Session, 3, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	users := usersUntil(a, opened.Session.Session, 3, nil)
	// Same entries, different reply text, in place (same inode).
	b, err := os.ReadFile(i.File)
	require.NoError(t, err)
	changed := bytes.Replace(b, []byte("Fixture prompt completed"), []byte("Fixture prompt rewritten"), 1)
	require.That(t, !bytes.Equal(changed, b), "fixture reply not found")
	require.NoError(t, os.WriteFile(i.File, changed, 0o600))
	a.forkFails(proto.CodeUnavailable, proto.ForkChanged, opened.Session.Session, users[1])
}
