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
	if _, e := w.fork(session, entry); e == nil || e.Code != code || e.Reason != reason {
		w.t.Fatalf("fork %s: got %+v, want %s/%s", entry, e, code, reason)
	}
}

func (w *wire) forked(session, entry string) proto.SessionForked {
	w.t.Helper()
	v, e := w.fork(session, entry)
	if e != nil {
		w.t.Fatalf("fork %s: %+v", entry, e)
	}
	return v
}

type forkHeader struct {
	Type, ID, Cwd, ParentSession string
	Fork                         struct {
		Version                            int
		SourceID, UserEntryID, CutoffEntry string
		Turn                               int
	} `json:"piGouiFork"`
}

func readFork(t *testing.T, file string) (forkHeader, string) {
	t.Helper()
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("fork mode %v", st.Mode())
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := bytes.Cut(b, []byte("\n"))
	var h forkHeader
	if err := json.Unmarshal(first, &h); err != nil {
		t.Fatal(err)
	}
	return h, string(b)
}

func TestForkLiveAndCold(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "FORK_TURN_TWO"}, nil)
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "FORK_TURN_THREE"}, nil)
	users := usersUntil(a, i.Session, 3, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	source, err := os.ReadFile(i.File)
	if err != nil {
		t.Fatal(err)
	}
	before := starts(t, f.root)
	b.call(proto.MethodDaemonInfo, nil, nil)
	b.events = nil

	// Bad addresses.
	a.fails(proto.CodeBadRequest, proto.MethodSessionFork, proto.SessionForkParams{Session: i.Session})
	a.fails(proto.CodeNotFound, proto.MethodSessionFork, proto.SessionForkParams{Session: "missing", Entry: users[1]})
	a.forkFails(proto.CodeUnavailable, proto.ForkNoTurn, i.Session, "nope/0")

	v := a.forked(i.Session, users[1])
	if v.Turn != 2 || v.ParentFile != i.File || filepath.Dir(v.File) != filepath.Dir(i.File) || v.File == i.File || !strings.HasPrefix(v.Name, "[1]") || v.Cwd == "" || v.NativeID == "" {
		t.Fatalf("%+v", v)
	}
	h, body := readFork(t, v.File)
	selected, _, _ := strings.Cut(users[1], "/")
	if h.Type != "session" || h.ID != v.NativeID || h.ParentSession != i.File || h.Fork.Version != 1 || h.Fork.SourceID != i.NativeID || h.Fork.UserEntryID == "" || h.Fork.Turn != 2 {
		t.Fatalf("header %+v; native %q selected %q file %q", h, i.NativeID, selected, i.File)
	}
	if !strings.Contains(body, "FORK_TURN_TWO") || !strings.Contains(body, "Fixture prompt completed") || strings.Contains(body, "FORK_TURN_THREE") {
		t.Fatalf("fork content:\n%s", body)
	}
	// Every client learns about it; the list nests it under its source.
	for !hasEvent(b.events, proto.EventSessionsChanged) {
		b.read()
	}
	var list proto.SessionsListResult
	b.call(proto.MethodSessionsList, proto.SessionsListParams{}, &list)
	found := false
	for _, s := range list.Sessions {
		found = found || s.File == v.File && s.ParentFile == i.File && s.Name == v.Name
	}
	if !found {
		t.Fatalf("fork not listed: %+v", list)
	}
	// Repeated forks never reuse a name; a bare entry id works too.
	if again := a.forked(i.Session, selected); again.File == v.File || !strings.HasPrefix(again.Name, "[2]") {
		t.Fatalf("%+v after %+v", again, v)
	}
	// The whole conversation while idle (pi-goui allows the last turn).
	if last := a.forked(i.Session, users[2]); last.Turn != 3 {
		t.Fatalf("%+v", last)
	}
	if after, _ := os.ReadFile(i.File); !bytes.Equal(after, source) {
		t.Fatal("source file changed")
	}
	if starts(t, f.root) != before {
		t.Fatal("fork started Pi")
	}

	// The fork is an ordinary session: it opens cold and takes a prompt.
	var opened proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: v.File}, &opened)
	if s := a.snapshot(opened.Session.Session); opened.Session.Phase != proto.PhaseCold || !strings.Contains(stringify(s.Items), "FORK_TURN_TWO") {
		t.Fatalf("%+v", opened.Session)
	}
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: opened.Session.Session, Text: "AFTER_FORK"}, nil)
	usersUntil(a, opened.Session.Session, 3, func(s proto.Snapshot) bool { return !s.Meta.Busy })

	// Cold source: read under a short lease, no Pi started.
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &opened)
	ref := opened.Session.Session
	cold := usersUntil(a, ref, 3, nil)
	before = starts(t, f.root)
	if c := a.forked(ref, cold[0]); c.Turn != 1 || !strings.HasPrefix(c.Name, "[") {
		t.Fatalf("%+v", c)
	}
	if starts(t, f.root) != before {
		t.Fatal("cold fork started Pi")
	}
	// Written by another process: refused, nothing read.
	release := externalLease(t, f.agent, i.File)
	a.forkFails(proto.CodeReadOnly, "", ref, cold[0])
	release()
	// An unreadable source fails plainly.
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &opened)
	if err := os.Chmod(i.File, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(i.File, 0o600) })
	a.forkFails(proto.CodeUnavailable, proto.ForkFailed, opened.Session.Session, cold[0])
}

// While a turn streams, earlier turns can be forked; the running one cannot.
func TestForkWhileRunning(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "FORK_EARLIER"}, nil)
	usersUntil(a, i.Session, 2, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-slow"}, nil)
	users := usersUntil(a, i.Session, 3, func(s proto.Snapshot) bool { return s.Meta.Busy && strings.Contains(stringify(s.Items), "slow1") })
	a.forkFails(proto.CodeUnavailable, proto.ForkBusyTurn, i.Session, users[2])
	v := a.forked(i.Session, users[1])
	_, body := readFork(t, v.File)
	if !strings.Contains(body, "FORK_EARLIER") || strings.Contains(body, "/mogu-slow") || strings.Contains(body, "slow1") {
		t.Fatalf("fork content:\n%s", body)
	}
	if s := a.snapshot(i.Session); !s.Meta.Busy {
		t.Fatal("fork interrupted the run")
	}
	a.forked(i.Session, users[0])
	a.call(proto.MethodSessionAbort, proto.SessionRef{Session: i.Session}, nil)
}

// A reply that stopped at an unanswered tool call is not a forkable turn.
func TestForkIncompleteReply(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-incomplete"}, nil)
	usersUntil(a, i.Session, 2, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "FORK_NEXT"}, nil)
	users := usersUntil(a, i.Session, 3, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	a.forkFails(proto.CodeUnavailable, proto.ForkIncompleteReply, i.Session, users[1])
	a.forked(i.Session, users[0])
}

// The history shown when choosing must still be the history on disk.
func TestForkRejectsChangedHistory(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "FORK_TURN_TWO"}, nil)
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "FORK_TURN_THREE"}, nil)
	usersUntil(a, i.Session, 3, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
	var opened proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &opened)
	users := usersUntil(a, opened.Session.Session, 3, nil)
	// Same entries, different reply text, in place (same inode).
	b, err := os.ReadFile(i.File)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(b, []byte("Fixture prompt completed"), []byte("Fixture prompt rewritten"), 1)
	if bytes.Equal(changed, b) {
		t.Fatal("fixture reply not found")
	}
	if err := os.WriteFile(i.File, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	a.forkFails(proto.CodeUnavailable, proto.ForkChanged, opened.Session.Session, users[1])
}
