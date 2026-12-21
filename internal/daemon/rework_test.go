//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func setupRPCOverrides(t *testing.T, idle time.Duration) fixture {
	t.Helper()
	enableRPCOverrides(t)
	return setup(t, idle)
}

func (f fixture) overrideRPC(t *testing.T, cfg map[string]any) {
	t.Helper()
	writeJSON(t, filepath.Join(f.root, "proxy.json"), cfg)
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

// Read the whole journal even for a negative assertion. Missing or malformed
// data must not turn "no command" green.
func wireCommands(t *testing.T, root, typ string) []map[string]any {
	t.Helper()
	rows := edgeRows(t, filepath.Join(root, "wire.jsonl"))
	require.That(t, len(rows) > 0, "missing Pi journal")
	var calls []map[string]any
	for _, row := range rows {
		if row["kind"] != "command" {
			continue
		}
		cmd, ok := row["command"].(map[string]any)
		require.That(t, ok && cmd["type"] != nil, "invalid Pi command", row)
		if cmd["type"] == typ {
			calls = append(calls, cmd)
		}
	}
	return calls
}

func commands(t *testing.T, root, typ string) int {
	t.Helper()
	return len(wireCommands(t, root, typ))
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
	f := setupRPCOverrides(t, 0)
	a := f.connect(t)
	checkFloods := func(want int) {
		t.Helper()
		got := 0
		for _, row := range edgeRows(t, filepath.Join(f.root, "wire.jsonl")) {
			if row["kind"] == "flood" {
				require.That(t, row["count"] == float64(3000), row)
				got++
			}
		}
		require.Thatf(t, got == want, "got %d floods, want %d", got, want)
	}
	f.overrideRPC(t, map[string]any{"flood": 3000})
	start := time.Now()
	i := a.create()
	d := time.Since(start)
	require.Thatf(t, d <= 5*time.Second, "start took %v", d)
	checkFloods(1)
	a.snapshot(i.Session)
	f.overrideRPC(t, map[string]any{"flood": 3000})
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
	checkFloods(2)
}

// F2: Pi reporting another session file or id must stop the writer at once.
func TestIdentityDriftStopsWriter(t *testing.T) {
	for name, state := range map[string]map[string]any{
		"file": {"sessionFile": "/elsewhere/other.jsonl"},
		"id":   {"sessionId": "drifted-id"},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupRPCOverrides(t, 0)
			a := f.connect(t)
			i := a.create()
			a.snapshot(i.Session)
			f.overrideRPC(t, map[string]any{"state": state})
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
			f := setupRPCOverrides(t, 40*time.Millisecond)
			f.overrideRPC(t, map[string]any{"commands": catalog})
			a := f.connect(t)
			requireIdleVeto(t, f, a, a.create())
		})
	}
}

// pi-goui context_stats: turn_end queries only the context usage; one query
// is in flight and triggers meanwhile coalesce; boundaries discard answers.
func TestTurnEndRefreshesContextUsage(t *testing.T) {
	f := setupRPCOverrides(t, 0)
	f.overrideRPC(t, map[string]any{"stats_step": true})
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

	// Each held query must finish through its successor before Pi's 1s
	// statsTimeout. Otherwise a timeout could look like a discarded reply.
	f.overrideRPC(t, map[string]any{"stats_step": true, "stats_hold": []int{4, 6}})
	var deadline time.Time
	wait := func(ok func(proto.Snapshot) bool) {
		t.Helper()
		a.until(i.Session, time.Until(deadline), func(s proto.Snapshot) bool {
			require.That(t, time.Now().Before(deadline), "stats query could have expired")
			require.That(t, s.Meta.Phase == proto.PhaseLive && s.Meta.BindingEpoch == i.BindingEpoch, "stats writer replaced")
			return ok(s)
		})
	}
	hold := func(number string) {
		t.Helper()
		deadline = time.Now().Add(time.Second)
		f.control(t, i, `{"type":"turn_end"}`)
		wait(func(s proto.Snapshot) bool { return s.Meta.Statuses["stats-held"] == number })
	}

	// Both subsequent turns reach the binding while query 4 is in flight.
	from := len(a.events)
	before := commands(t, f.root, "get_session_stats")
	hold("4")
	f.control(t, i, `{"type":"turn_end"}`, `{"type":"turn_end"}`,
		`{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"turns"}`)
	wait(func(s proto.Snapshot) bool { return s.Meta.Statuses["fence"] == "turns" })
	n := commands(t, f.root, "get_session_stats") - before
	require.Thatf(t, n == 1, "%d stats queries before releasing 4", n)
	f.control(t, i, `{"type":"fixture_release_stats","number":4}`)
	wait(func(s proto.Snapshot) bool { return s.Meta.Statuses["stats-reply"] == "5" && tokens(s) == 50000 })
	n = commands(t, f.root, "get_session_stats") - before
	require.Thatf(t, n == 2, "%d stats queries for three coalesced turns", n)

	// An answer overtaken by an authoritative boundary is discarded.
	before = commands(t, f.root, "get_session_stats")
	hold("6")
	f.control(t, i, `{"type":"compaction_start"}`,
		`{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"compaction"}`)
	wait(func(s proto.Snapshot) bool { return s.Meta.Compacting && s.Meta.Statuses["fence"] == "compaction" })
	f.control(t, i, `{"type":"fixture_release_stats","number":6}`)
	wait(func(s proto.Snapshot) bool { return s.Meta.Statuses["stats-reply"] == "6" })
	n = commands(t, f.root, "get_session_stats") - before
	require.Thatf(t, n == 1, "%d stats queries", n)
	got = tokens(a.snapshot(i.Session))
	require.Thatf(t, got == 50000, "stale answer applied: %d", got)

	// The status and the stats worker can race. A subsequent refresh cannot
	// publish until the binding has consumed the discarded reply.
	f.control(t, i, `{"type":"compaction_end"}`)
	wait(func(s proto.Snapshot) bool { return tokens(s) == 70000 })
	for _, p := range decodedWireEvents[proto.Patch](t, a.events[from:], proto.EventSessionPatch) {
		if p.Meta != nil && p.Meta.Stats.ContextTokens != nil {
			n := *p.Meta.Stats.ContextTokens
			require.That(t, n != 40000 && n != 60000, "superseded stats published", n)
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
