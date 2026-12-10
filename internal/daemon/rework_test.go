//go:build linux

package daemon_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

// TestHelperLeaseOwner holds a session writer lease in a separate process, as
// another Pi instance would. A lease held by the test process itself could be
// inherited for an instant by a child the daemon forks concurrently.
func TestHelperLeaseOwner(t *testing.T) {
	agent, file := os.Getenv("MOGU_LEASE_AGENT"), os.Getenv("MOGU_LEASE_FILE")
	if agent == "" {
		return
	}
	lease, err := rpc.AcquireSession(agent, file)
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
	fmt.Println("ready")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	if err = lease.Close(); err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
	fmt.Println("released")
	os.Exit(0)
}

// externalLease returns once another process owns file; release waits until
// that process has released it.
func externalLease(t *testing.T, agent, file string) (release func()) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelperLeaseOwner$")
	cmd.Env = append(os.Environ(), "MOGU_LEASE_AGENT="+agent, "MOGU_LEASE_FILE="+file)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	if !lines.Scan() || lines.Text() != "ready" {
		t.Fatalf("lease owner: %q", lines.Text())
	}
	done := false
	release = func() {
		if done {
			return
		}
		done = true
		in.Close()
		if !lines.Scan() || lines.Text() != "released" {
			t.Fatalf("lease owner: %q", lines.Text())
		}
		_ = cmd.Wait()
	}
	t.Cleanup(release)
	return release
}

// setupPi is setup with another Pi executable (e.g. the fault proxy).
func setupPi(t *testing.T, idle time.Duration, pi string) fixture {
	t.Helper()
	f := setup(t, idle) // isolated environment, replaced server below
	f.s.Close()
	s, err := daemon.New(daemon.Config{Token: "secret", Cwd: f.root, AgentDir: f.agent, Pi: pi, IdleTimeout: idle})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.LocalHandler())
	t.Cleanup(func() { s.Close(); srv.Close() })
	f.s, f.url = s, "ws"+strings.TrimPrefix(srv.URL, "http")+proto.WSPath
	return f
}
func setupProxy(t *testing.T, idle time.Duration) fixture {
	t.Helper()
	bin, err := filepath.Abs("../../tests/fake_daemon_cases.py")
	if err != nil {
		t.Fatal(err)
	}
	return setupPi(t, idle, bin)
}
func (f fixture) proxy(t *testing.T, cfg map[string]any) {
	t.Helper()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(f.root, "proxy.tmp")
	if err = os.WriteFile(tmp, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(tmp, filepath.Join(f.root, "proxy.json")); err != nil {
		t.Fatal(err)
	}
}
func (f fixture) control(t *testing.T, i proto.SessionInfo, lines ...string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(f.root, fmt.Sprintf("control-%d.jsonl", pidOf(t, i))), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, l := range lines {
		if _, err = fmt.Fprintln(file, l); err != nil {
			t.Fatal(err)
		}
	}
}

// commands counts the Pi commands of one type that the fake received.
func commands(t *testing.T, root, typ string) int {
	t.Helper()
	file, err := os.Open(filepath.Join(root, "wire.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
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
		if time.Now().After(deadline) {
			w.t.Fatalf("condition not reached: %+v", s.Meta)
		}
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
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("start took %v", d)
	}
	a.snapshot(i.Session)
	f.proxy(t, map[string]any{"flood": 3000})
	start = time.Now()
	a.call(proto.MethodSessionSetModel, proto.SetModelParams{Session: i.Session, Provider: "test", ID: "fixture-second"}, nil)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("refresh took %v", d)
	}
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
			// set_thinking_level refreshes the projection afterwards.
			a.call(proto.MethodSessionSetThinking, proto.SetThinkingParams{Session: i.Session, Level: "high"}, nil)
			s := a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseFailed })
			if !strings.Contains(s.Meta.Error, "identity") {
				t.Fatal(s.Meta.Error)
			}
			gone(t, pidOf(t, i))
			prompts := commands(t, f.root, "prompt")
			// The next write starts from disk; the drift is detected again
			// before any command reaches Pi.
			a.fails(proto.CodeBackend, proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "after drift"})
			if commands(t, f.root, "prompt") != prompts {
				t.Fatal("prompt reached a Pi with an unexpected identity")
			}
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
			var live proto.SessionsLive
			a.call(proto.MethodSessionsLive, nil, &live)
			if len(live.Sessions) != 1 || live.Sessions[0].Phase != proto.PhaseLive {
				t.Fatalf("writer released on unknown activity: %+v", live)
			}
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
	if got := tokens(a.snapshot(i.Session)); got != 10000 {
		t.Fatalf("startup tokens %d", got)
	}
	f.control(t, i, `{"type":"turn_end"}`)
	a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return tokens(s) == 20000 })

	// Coalesce: three turns while the first query is delayed → two queries.
	f.proxy(t, map[string]any{"stats_step": true, "stats_delay": 0.3})
	before := commands(t, f.root, "get_session_stats")
	f.control(t, i, `{"type":"turn_end"}`, `{"type":"turn_end"}`, `{"type":"turn_end"}`)
	a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return tokens(s) == 40000 })
	time.Sleep(500 * time.Millisecond)
	if n := commands(t, f.root, "get_session_stats") - before; n != 2 {
		t.Fatalf("%d stats queries for three coalesced turns", n)
	}

	// An answer overtaken by an authoritative boundary is discarded.
	before = commands(t, f.root, "get_session_stats")
	f.control(t, i, `{"type":"turn_end"}`, `{"type":"compaction_start"}`)
	time.Sleep(800 * time.Millisecond)
	if n := commands(t, f.root, "get_session_stats") - before; n != 1 {
		t.Fatalf("%d stats queries", n)
	}
	if got := tokens(a.snapshot(i.Session)); got != 40000 {
		t.Fatalf("stale answer applied: %d", got)
	}
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.invalid", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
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
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	var r proto.FSGitResult
	a.call(proto.MethodFSGit, proto.FSGitParams{Cwd: repo}, &r)
	if r.Git == nil || r.Git.Branch != "main" || r.Git.Untracked != 1 {
		t.Fatalf("%+v", r.Git)
	}
	r = proto.FSGitResult{}
	a.call(proto.MethodFSGit, proto.FSGitParams{Cwd: t.TempDir()}, &r)
	if r.Git != nil {
		t.Fatalf("non-repository: %+v", r.Git)
	}
	a.fails(proto.CodeNotFound, proto.MethodFSGit, proto.FSGitParams{Cwd: filepath.Join(repo, "missing")})
	a.fails(proto.CodeBadRequest, proto.MethodFSGit, proto.FSGitParams{Cwd: "relative"})
	a.fails(proto.CodeBadRequest, proto.MethodFSGit, proto.FSGitParams{Cwd: filepath.Join(repo, "new.txt")})
	detached := t.TempDir()
	gitRun(t, detached, "init", "-q", "-b", "main")
	gitRun(t, detached, "commit", "-q", "--allow-empty", "-m", "init")
	gitRun(t, detached, "checkout", "-q", "--detach")
	hash := gitRun(t, detached, "rev-parse", "--short=8", "HEAD")
	a.call(proto.MethodFSGit, proto.FSGitParams{Cwd: detached}, &r)
	if r.Git == nil || r.Git.Branch != hash {
		t.Fatalf("detached: %+v want %s", r.Git, hash)
	}
	// Concurrent queries for one directory all receive an answer.
	var ids []uint64
	for range 8 {
		ids = append(ids, a.send(proto.MethodFSGit, proto.FSGitParams{Cwd: repo}))
	}
	for _, id := range ids {
		var g proto.FSGitResult
		if e := a.wait(id, &g); e != nil || g.Git == nil || g.Git.Branch != "main" {
			t.Fatalf("%v %+v", e, g.Git)
		}
	}

	// Meta.Git: filled on open/subscribe, refreshed after a settled run.
	var opened proto.SessionOpened
	a.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: repo}, &opened)
	s := a.until(opened.Session.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Git != nil })
	if s.Meta.Git.Branch != "main" || s.Meta.Git.Untracked != 1 {
		t.Fatalf("%+v", s.Meta.Git)
	}
	// An unchanged status publishes nothing.
	time.Sleep(200 * time.Millisecond)
	a.snapshot(opened.Session.Session)
	a.events = nil
	time.Sleep(300 * time.Millisecond)
	a.call(proto.MethodSessionsLive, nil, nil)
	if hasEvent(a.events, proto.EventSessionPatch) {
		t.Fatal("unchanged git status was published")
	}
	if err := os.WriteFile(filepath.Join(repo, "second.txt"), []byte("y"), 0600); err != nil {
		t.Fatal(err)
	}
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: opened.Session.Session, Text: "turn"}, nil)
	deadline := time.Now().Add(3 * time.Second)
	for {
		var p proto.Patch
		a.read()
		ev := a.events[len(a.events)-1]
		if ev.Event == proto.EventSessionPatch && json.Unmarshal(ev.Data, &p) == nil && p.Meta != nil && p.Meta.Git != nil && p.Meta.Git.Untracked == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("git status not refreshed after the run settled")
		}
	}
}

func TestListParentAndDaemonClock(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	before := time.Now().UnixMilli()
	var info proto.DaemonInfo
	a.call(proto.MethodDaemonInfo, nil, &info)
	if info.Now < before || info.Now > time.Now().UnixMilli() {
		t.Fatalf("now %d", info.Now)
	}
	i := a.create()
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	raw, err := os.ReadFile(i.File)
	if err != nil {
		t.Fatal(err)
	}
	header, rest, _ := strings.Cut(string(raw), "\n")
	var h map[string]any
	if err = json.Unmarshal([]byte(header), &h); err != nil {
		t.Fatal(err)
	}
	h["id"], h["parentSession"] = "child-session", i.File
	b, _ := json.Marshal(h)
	child := filepath.Join(filepath.Dir(i.File), "child.jsonl")
	if err = os.WriteFile(child, append(append(b, '\n'), rest...), 0600); err != nil {
		t.Fatal(err)
	}
	var list proto.SessionsListResult
	a.call(proto.MethodSessionsList, proto.SessionsListParams{}, &list)
	found := false
	for _, s := range list.Sessions {
		if s.File == child {
			found = s.ParentFile == i.File
		} else if s.ParentFile != "" {
			t.Fatalf("unexpected parent %+v", s)
		}
	}
	if !found {
		t.Fatalf("%+v", list)
	}
}

// F7: a failed session.new leaves no handle, even when two fail at once.
func TestFailedNewLeavesNoHandle(t *testing.T) {
	for name, pi := range map[string]string{"exits": "/bin/false", "missing": "/nonexistent/pi"} {
		t.Run(name, func(t *testing.T) {
			f := setupPi(t, 0, pi)
			a := f.connect(t)
			ids := []uint64{a.send(proto.MethodSessionNew, proto.SessionNewParams{}), a.send(proto.MethodSessionNew, proto.SessionNewParams{})}
			for _, id := range ids {
				if e := a.wait(id, nil); e == nil {
					t.Fatal("start unexpectedly succeeded")
				}
			}
			var live proto.SessionsLive
			a.call(proto.MethodSessionsLive, nil, &live)
			if len(live.Sessions) != 0 {
				t.Fatalf("failed handles left behind: %+v", live)
			}
		})
	}
}

// F8: ReadOnly follows the current lock owner of a writer-less handle.
func TestColdOwnerFollowsLock(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	release := externalLease(t, f.agent, i.File)
	var opened proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &opened)
	if !opened.Session.ReadOnly || opened.Session.Phase != proto.PhaseCold {
		t.Fatalf("foreign writer not reported on open: %+v", opened.Session)
	}
	ref := proto.SessionRef{Session: opened.Session.Session}
	a.fails(proto.CodeReadOnly, proto.MethodSessionModels, ref)
	release()
	a.until(ref.Session, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.ReadOnly && s.Meta.Error == "" })
	if starts(t, f.root) != 1 {
		t.Fatal("ownership check started Pi")
	}
	// Taken again by someone else: a re-open reports it without a write.
	externalLease(t, f.agent, i.File)
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, nil)
	a.until(ref.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.ReadOnly })
}

// F1: a mutation targets the history the handle shows; a replacement file at
// the same path with the same native id is rejected, not changed.
func TestMutationRejectsReplacedSelection(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, nil)
	raw, err := os.ReadFile(i.File)
	if err != nil {
		t.Fatal(err)
	}
	backup := i.File + ".restore"
	if err = os.WriteFile(backup, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(backup, i.File); err != nil {
		t.Fatal(err)
	}
	a.fails(proto.CodeBadRequest, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: i.File, Force: true})
	a.fails(proto.CodeBadRequest, proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "x"})
	after, err := os.ReadFile(i.File)
	if err != nil || string(after) != string(raw) {
		t.Fatal("replacement history was modified")
	}
}

// F6: a mutation lease whose release fails stays owned and is retried; the
// committed change is reported as done and never repeated.
func TestMutationLeaseReleaseRetried(t *testing.T) {
	t.Cleanup(daemon.FailLeaseRelease(2, 100*time.Millisecond)) // after the server closed
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "renamed once"}, nil)
	raw, err := os.ReadFile(i.File)
	if err != nil || strings.Count(string(raw), "renamed once") != 1 {
		t.Fatal("rename not applied exactly once")
	}
	if l, err := rpc.AcquireSession(f.agent, i.File); err == nil {
		l.Close()
		t.Fatal("lease released although its release failed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		l, err := rpc.AcquireSession(f.agent, i.File)
		if err == nil {
			l.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("lease never released: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if raw2, _ := os.ReadFile(i.File); string(raw2) != string(raw) {
		t.Fatal("retry repeated the change")
	}
}

// F6 at shutdown: an unreleased mutation lease is reported by Close.
func TestUnreleasedLeaseReportedAtShutdown(t *testing.T) {
	t.Cleanup(daemon.FailLeaseRelease(1<<30, time.Hour))
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "x"}, nil)
	if err := f.s.Close(); err == nil || !strings.Contains(err.Error(), "lease") {
		t.Fatalf("shutdown did not report the pending release: %v", err)
	}
}
