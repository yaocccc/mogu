//go:build linux

package daemon_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// setupPi is setup with another Pi executable (e.g. the fault proxy).
func setupPi(t *testing.T, idle time.Duration, pi string) fixture {
	t.Helper()
	f := setup(t, idle) // isolated environment, replaced server below
	f.s.Close()
	return f.serve(t, daemon.Config{Token: "secret", Cwd: f.root, BackendConfigs: daemon.FixturePiBackend(f.agent, pi), IdleTimeout: idle})
}
func setupProxy(t *testing.T, idle time.Duration) fixture {
	t.Helper()
	return setupPi(t, idle, fixtureScript(t, fakeProxyScript))
}
func (f fixture) proxy(t *testing.T, cfg map[string]any) {
	t.Helper()
	b, err := json.Marshal(cfg)
	require.NoError(t, err)
	tmp := filepath.Join(f.root, "proxy.tmp")
	require.NoError(t, os.WriteFile(tmp, b, 0600))
	require.NoError(t, os.Rename(tmp, filepath.Join(f.root, "proxy.json")))
}
func (f fixture) control(t *testing.T, i proto.SessionInfo, lines ...string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(f.root, fmt.Sprintf("control-%d.jsonl", pidOf(t, i))), os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	defer file.Close()
	for _, l := range lines {
		_, err = fmt.Fprintln(file, l)
		require.NoError(t, err)
	}
}

// commands counts the Pi commands of one type that the fake received.
func commands(t *testing.T, root, typ string) int {
	t.Helper()
	file, err := os.Open(filepath.Join(root, "wire.jsonl"))
	require.NoError(t, err)
	defer file.Close()
	n := 0
	scan := bufio.NewScanner(file)
	scan.Buffer(nil, 1<<24)
	for scan.Scan() {
		var r struct {
			Kind    string
			Command struct{ Type string }
		}
		if json.Unmarshal(scan.Bytes(), &r) == nil && r.Kind == "command" && r.Command.Type == typ {
			n++
		}
	}
	return n
}

// until polls a fresh subscription snapshot until ok or the deadline.
func (w *wire) until(session string, d time.Duration, ok func(proto.Snapshot) bool) proto.Snapshot {
	w.t.Helper()
	deadline := time.Now().Add(d)
	for {
		s := w.snapshot(session)
		if ok(s) {
			return s
		}
		require.Thatf(w.t, !(time.Now().After(deadline)), "condition not reached: %+v", s.Meta)
		time.Sleep(20 * time.Millisecond)
	}
}

// F4: the actor consumed events and also waited for Pi responses on the same
// stdout. More events than the queue holds before a response stalled it.
func TestEventFloodDoesNotStallStartOrRefresh(t *testing.T) {
	f := setupProxy(t, 0)
	a := f.connect(t)
	f.proxy(t, map[string]any{"flood": 3000})
	start := time.Now()
	i := a.create()
	d := time.Since(start)
	require.Thatf(t, d <= 5*time.Second, "start took %v", d)
	a.snapshot(i.Session)
	f.proxy(t, map[string]any{"flood": 3000})
	start = time.Now()
	selection := a.secondPiRoute(i)
	result := callResult[proto.SelectionResult](a, proto.MethodSessionSelectRoute, selection)
	i.SelectedRoute, i.SelectionVersion = selection.RouteID, result.SelectionVersion
	a.turn(i, "refresh under flood")
	d = time.Since(start)
	require.Thatf(t, d <= 5*time.Second, "refresh took %v", d)
	a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseLive && s.Meta.Model.ID == "fixture-second"
	})
}

// F2: Pi reporting another session file or id must stop the writer at once.
func TestIdentityDriftStopsWriter(t *testing.T) {
	for name, state := range map[string]map[string]any{
		"file": {"sessionFile": "/elsewhere/other.jsonl"},
		"id":   {"sessionId": "drifted-id"},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupProxy(t, 0)
			a := f.connect(t)
			i := a.create()
			a.snapshot(i.Session)
			f.proxy(t, map[string]any{"state": state})
			// A routed settings change must detect drift during its preflight
			// refresh, before applying the level or delivering the prompt.
			q := submitParams(i, "during drift")
			q.LocalRoute, q.Thinking = true, "high"
			op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, q)
			require.That(t, op.OperationID == q.OperationID && op.State == "failed", op)
			s := a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseFailed })
			require.That(t, strings.Contains(s.Meta.Error, "identity"), s.Meta.Error)
			gone(t, pidOf(t, i))
			require.That(t, commands(t, f.root, "prompt") == 0 && commands(t, f.root, "set_thinking_level") == 0, "wrote after identity drift")
			// The next write starts from disk; the drift is detected again
			// before any prompt reaches Pi.
			q = submitParams(s.Meta.SessionInfo, "after drift")
			op = callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, q)
			require.That(t, op.OperationID == q.OperationID && op.State == "failed" && starts(t, f.root) == 2, op)
			require.That(t, commands(t, f.root, "prompt") == 0, "prompt reached a Pi with an unexpected identity")
		})
	}
}

// F5: a malformed command catalog is unknown, never "bridge absent".
func TestMalformedCatalogKeepsWriter(t *testing.T) {
	for name, catalog := range map[string]any{"object": map[string]any{}, "null": nil, "commands-null": map[string]any{"commands": nil}} {
		t.Run(name, func(t *testing.T) {
			f := setupProxy(t, 40*time.Millisecond)
			f.proxy(t, map[string]any{"commands": catalog})
			a := f.connect(t)
			i := a.create()
			time.Sleep(300 * time.Millisecond)
			live := callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil)
			require.Thatf(t, len(live.Sessions) == 1 && live.Sessions[0].Phase == proto.PhaseLive, "writer released on unknown activity: %+v", live)
			a.fails(proto.CodeBusy, proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session})
			a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
			gone(t, pidOf(t, i))
		})
	}
}

// pi-goui context_stats: turn_end queries only the context usage; one query
// is in flight and triggers meanwhile coalesce; boundaries discard answers.
func TestTurnEndRefreshesContextUsage(t *testing.T) {
	f := setupProxy(t, 0)
	f.proxy(t, map[string]any{"stats_step": true})
	a := f.connect(t)
	i := a.create()
	tokens := func(s proto.Snapshot) int {
		if s.Meta.Stats.ContextTokens == nil {
			return -1
		}
		return *s.Meta.Stats.ContextTokens
	}
	got := tokens(a.snapshot(i.Session))
	// Routed creation reads stats at startup and again to verify set_model.
	require.Thatf(t, got == 20000, "startup tokens %d", got)
	f.control(t, i, `{"type":"turn_end"}`)
	a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return tokens(s) == 30000 })

	// Coalesce: three turns while the first query is delayed → two queries.
	f.proxy(t, map[string]any{"stats_step": true, "stats_delay": 0.3, "stats_fence": true})
	before := commands(t, f.root, "get_session_stats")
	f.control(t, i, `{"type":"turn_end"}`, `{"type":"turn_end"}`, `{"type":"turn_end"}`,
		`{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"turns"}`)
	a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Statuses["fence"] == "turns" && tokens(s) == 50000
	})
	// The proxy emits this status only after flushing the numbered reply,
	// not when the fake receives the request or schedules its timer.
	waitReply := func(number string) {
		t.Helper()
		a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
			require.That(t, s.Meta.Phase == proto.PhaseLive && s.Meta.BindingEpoch == i.BindingEpoch, "stats writer replaced")
			return s.Meta.Statuses["stats-reply"] == number
		})
	}
	waitReply("5")
	n := commands(t, f.root, "get_session_stats") - before
	require.Thatf(t, n == 2, "%d stats queries for three coalesced turns", n)

	// An answer overtaken by an authoritative boundary is discarded.
	from := len(a.events)
	before = commands(t, f.root, "get_session_stats")
	f.control(t, i, `{"type":"turn_end"}`, `{"type":"compaction_start"}`,
		`{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"compaction"}`)
	a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Statuses["fence"] == "compaction"
	})
	waitReply("6")
	n = commands(t, f.root, "get_session_stats") - before
	require.Thatf(t, n == 1, "%d stats queries", n)
	got = tokens(a.snapshot(i.Session))
	require.Thatf(t, got == 50000, "stale answer applied: %d", got)

	// The status and the stats worker can race. A subsequent refresh cannot
	// publish until the binding has consumed the discarded reply.
	f.control(t, i, `{"type":"compaction_end"}`)
	a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return tokens(s) == 70000 })
	for _, p := range decodedWireEvents[proto.Patch](t, a.events[from:], proto.EventSessionPatch) {
		if p.Meta != nil {
			n := p.Meta.Stats.ContextTokens
			require.That(t, n == nil || *n != 60000, "stale answer published")
		}
	}
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.invalid", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.Thatf(t, err == nil, "git %v: %v %s", args, err, out)
	return strings.TrimSpace(string(out))
}

func TestGitStatus(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	f := setup(t, 0)
	a := f.connect(t)
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q", "-b", "main")
	gitRun(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "new.txt"), []byte("x"), 0600))
	r := callResult[proto.FSGitResult](a, proto.MethodFSGit, proto.FSGitParams{Cwd: repo})
	require.Thatf(t, r.Git != nil && r.Git.Branch == "main" && r.Git.Untracked == 1, "%+v", r.Git)
	r = proto.FSGitResult{}
	a.call(proto.MethodFSGit, proto.FSGitParams{Cwd: t.TempDir()}, &r)
	require.Thatf(t, r.Git == nil, "non-repository: %+v", r.Git)
	a.fails(proto.CodeNotFound, proto.MethodFSGit, proto.FSGitParams{Cwd: filepath.Join(repo, "missing")})
	a.fails(proto.CodeBadRequest, proto.MethodFSGit, proto.FSGitParams{Cwd: "relative"})
	a.fails(proto.CodeBadRequest, proto.MethodFSGit, proto.FSGitParams{Cwd: filepath.Join(repo, "new.txt")})
	detached := t.TempDir()
	gitRun(t, detached, "init", "-q", "-b", "main")
	gitRun(t, detached, "commit", "-q", "--allow-empty", "-m", "init")
	gitRun(t, detached, "checkout", "-q", "--detach")
	hash := gitRun(t, detached, "rev-parse", "--short=8", "HEAD")
	a.call(proto.MethodFSGit, proto.FSGitParams{Cwd: detached}, &r)
	require.Thatf(t, r.Git != nil && r.Git.Branch == hash, "detached: %+v want %s", r.Git, hash)
	// Concurrent queries for one directory all receive an answer.
	var ids []uint64
	for range 8 {
		ids = append(ids, a.send(proto.MethodFSGit, proto.FSGitParams{Cwd: repo}))
	}
	for _, id := range ids {
		var g proto.FSGitResult
		e := a.wait(id, &g)
		require.Thatf(t, e == nil && g.Git != nil && g.Git.Branch == "main", "%v %+v", e, g.Git)
	}

	// Meta.Git: filled on open/subscribe, refreshed after a settled run.
	draft := a.piDraft()
	draft.Cwd = repo
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionNew, draft)
	s := a.until(opened.Session.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Git != nil })
	require.Thatf(t, s.Meta.Git.Branch == "main" && s.Meta.Git.Untracked == 1, "%+v", s.Meta.Git)
	// An unchanged status publishes nothing.
	time.Sleep(200 * time.Millisecond)
	a.snapshot(opened.Session.Session)
	a.events = nil
	time.Sleep(300 * time.Millisecond)
	a.call(proto.MethodSessionsLive, nil, nil)
	require.That(t, !hasEvent(a.events, proto.EventSessionPatch), "unchanged git status was published")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "second.txt"), []byte("y"), 0600))
	a.turn(opened.Session, "turn")
	deadline := time.Now().Add(3 * time.Second)
	for n := 0; ; n++ {
		for n == len(a.events) {
			a.read()
		}
		var p proto.Patch
		ev := a.events[n]
		if ev.Event == proto.EventSessionPatch && json.Unmarshal(ev.Data, &p) == nil && p.Meta != nil && p.Meta.Git != nil && p.Meta.Git.Untracked == 2 {
			break
		}
		require.That(t, !time.Now().After(deadline), "git status not refreshed after the run settled")
	}
}

func TestListParentAndDaemonClock(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	before := time.Now().UnixMilli()
	info := callResult[proto.DaemonInfo](a, proto.MethodDaemonInfo, nil)
	require.Thatf(t, info.Now >= before && info.Now <= time.Now().UnixMilli(), "now %d", info.Now)
	i := a.create()
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	raw, err := os.ReadFile(i.File)
	require.NoError(t, err)
	header, rest, _ := strings.Cut(string(raw), "\n")
	var h map[string]any
	require.NoError(t, json.Unmarshal([]byte(header), &h))
	// Native discovery verifies the source ID as well as the path before
	// exposing the parent as a logical session.
	h["piGouiFork"] = map[string]any{"version": 1, "sourceId": h["id"]}
	h["id"], h["parentSession"] = "child-session", i.File
	b, _ := json.Marshal(h)
	child := filepath.Join(filepath.Dir(i.File), "child.jsonl")
	require.NoError(t, os.WriteFile(child, append(append(b, '\n'), rest...), 0600))
	a.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	discoveryWait(t, a, func(list proto.SessionsListResult) bool {
		var found, parent bool
		for _, s := range list.Sessions {
			if s.File == child {
				found = s.ParentLogicalID == i.LogicalID && s.ParentLogicalID != ""
			} else if s.ParentLogicalID != "" || s.ParentFile != "" {
				t.Fatalf("unexpected parent %+v", s)
			} else if s.LogicalID == i.LogicalID {
				parent = s.File == i.File
			}
		}
		return found && parent
	})
}

// F7: a failed session.new leaves no handle, even when two fail at once.
func TestFailedNewLeavesNoHandle(t *testing.T) {
	for _, name := range []string{"exits", "missing"} {
		t.Run(name, func(t *testing.T) {
			pi := "/bin/false"
			if name == "missing" {
				// A missing executable at discovery time has no selectable
				// route. Lose the binary after preview to exercise real starts.
				pi = filepath.Join(t.TempDir(), "pi")
				require.NoError(t, os.Symlink(fixtureScript(t, fakeRPCScript), pi))
			}
			f := setupPi(t, 0, pi)
			a := f.connect(t)
			first, second := a.piDraft(), a.piDraft()
			if name == "missing" {
				require.NoError(t, os.Remove(pi))
			}
			ids := []uint64{a.send(proto.MethodSessionNew, first), a.send(proto.MethodSessionNew, second)}
			for _, id := range ids {
				err := a.wait(id, nil)
				require.That(t, err != nil && err.Reason == "creation_unconfirmed", err)
			}
			live := callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil)
			require.Thatf(t, len(live.Sessions) == 0, "failed handles left behind: %+v", live)
		})
	}
}

// F1: a mutation targets the history the handle shows; a replacement file at
// the same path with the same native id is rejected, not changed.
func TestMutationRejectsReplacedSelection(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}, nil)
	raw, err := os.ReadFile(i.File)
	require.NoError(t, err)
	backup := i.File + ".restore"
	require.NoError(t, os.WriteFile(backup, raw, 0600))
	require.NoError(t, os.Rename(backup, i.File))
	a.fails(proto.CodeBadRequest, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: i.File, Force: true})
	a.fails(proto.CodeBadRequest, proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "x"})
	after, err := os.ReadFile(i.File)
	require.That(t, err == nil && string(after) == string(raw), "replacement history was modified")
}
