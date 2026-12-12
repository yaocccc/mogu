//go:build linux

package daemon_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

// A metadata-only stdio peer. Record even unsupported calls: an erroneous
// attempt to start/resume must fail the zero-writer assertion, not just fail RPC.
const discoveryPagePeer = `#!/usr/bin/env python3
import json, os, sys, time
from pathlib import Path
home = Path(os.environ['CODEX_HOME'])
def row(pair):
    ident, cwd = pair
    return dict(id=ident, sessionId=ident, cwd=cwd or None, source='cli', ephemeral=False, updatedAt=1)
for line in sys.stdin:
    req=json.loads(line)
    if 'id' not in req: continue
    m=req['method']; p=req.get('params',{}); cursor=p.get('cursor') or ''
    with (home/'calls').open('a') as f: print(m, cursor, file=f)
    result={}; error=None
    if m=='initialize': result=dict(codexHome=str(home), platformFamily='unix', platformOs='linux', userAgent='discovery-fixture')
    elif m=='thread/list':
        if cursor=='second':
            if (home/'hold').exists():
                (home/'entered').touch()
                while (home/'hold').exists(): time.sleep(.005)
            if (home/'denied').exists():
                error=dict(code=-32001, message='fixture: authentication required')
                (home/'sent-auth-error').touch()
        pages=json.loads((home/'pages').read_text())
        result=dict(data=[row(x) for x in pages[bool(cursor)]], nextCursor=None if cursor else 'second')
    elif m=='model/list': result=dict(data=[dict(model='edge', displayName='Edge', inputModalities=['text'])], nextCursor=None)
    elif m=='thread/read':
        pages=json.loads((home/'pages').read_text()); t=next(row(x) for page in pages for x in page if x[0]==p['threadId'])
        t['turns']=[dict(id='turn1', status='completed', items=[dict(type='agentMessage',id='item1',text='history of '+t['id'])])] if p.get('includeTurns') else []
        result=dict(thread=t)
    else: error=dict(code=-32601, message='unsupported')
    print(json.dumps({'id':req['id'], **({'error':error} if error else {'result':result})}),flush=True)
`

type discoveryPages [2][][2]string

func discoveryFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0700); err != nil {
		t.Fatal(err)
	}
}
func newDiscoveryConfig(t *testing.T) daemon.Config {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	bin := filepath.Join(root, "peer")
	discoveryFile(t, bin, discoveryPagePeer)
	return daemon.Config{Cwd: root, StateDir: filepath.Join(root, "state"), AgentDir: filepath.Join(root, "unused-agent"), Token: "secret", NoPlanUsage: true}
}
func addDiscoveryHome(t *testing.T, cfg *daemon.Config, id string, p discoveryPages) string {
	t.Helper()
	home := filepath.Join(cfg.Cwd, id)
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(home, "pages"), p)
	cfg.BackendConfigs = append(cfg.BackendConfigs, daemon.BackendConfig{ID: id, Driver: "codex", Enabled: true, Bin: filepath.Join(cfg.Cwd, "peer"), Root: home})
	return home
}
func discoveryList(w *wire) proto.SessionsListResult {
	var l proto.SessionsListResult
	w.call(proto.MethodSessionsList, proto.SessionsListParams{}, &l)
	return l
}

// These fixtures have distinct thread IDs across instances. Check both
// directions so a duplicate row cannot stand in for a lost second-page row.
func discoveryIDs(t *testing.T, rows []proto.SessionSummary) map[string]string {
	t.Helper()
	ids := make(map[string]string, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.NativeID == "" || row.LogicalID == "" || ids[row.NativeID] != "" || seen[row.LogicalID] {
			t.Fatalf("missing or duplicate discovery identity: %+v", row)
		}
		ids[row.NativeID] = row.LogicalID
		seen[row.LogicalID] = true
	}
	return ids
}
func discoveryStatus(l proto.SessionsListResult, id string) proto.ScanStatus {
	for _, s := range l.Discovery {
		if s.Instance == id {
			return s
		}
	}
	return proto.ScanStatus{}
}
func discoveryWait(t *testing.T, w *wire, pred func(proto.SessionsListResult) bool) proto.SessionsListResult {
	t.Helper()
	var l proto.SessionsListResult
	waitFor(t, 5*time.Second, "expected native discovery page/status", func() bool { l = discoveryList(w); return pred(l) })
	return l
}
func releaseDiscoveryPage(t *testing.T, home string) {
	t.Helper()
	if e := os.Remove(filepath.Join(home, "hold")); e != nil {
		t.Fatal(e)
	}
}
func noDiscoveryWriter(t *testing.T, home string) {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(home, "calls"))
	if e != nil {
		t.Fatal(e)
	}
	for _, m := range strings.Fields(string(b)) {
		switch m {
		case "thread/start", "thread/resume", "turn/start", "turn/steer":
			t.Fatalf("unexpected native write %s", m)
		}
	}
}

func TestMultiBackendDiscoveryWorktreesWire(t *testing.T) {
	cfg := newDiscoveryConfig(t)
	repo := filepath.Join(cfg.Cwd, "main", "project")
	tree := filepath.Join(cfg.Cwd, "linked", "project")
	alias := filepath.Join(cfg.Cwd, "alias")
	for _, p := range []string{repo, filepath.Dir(tree)} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + cfg.Cwd, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LC_ALL=C"}
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("git %s: %s (%v)", args[0], b, e)
		}
		return string(b)
	}
	git("init", "--template=")
	git("worktree", "add", "--orphan", "-b", "linked", tree)
	if !strings.Contains(git("worktree", "list", "--porcelain"), "worktree "+tree+"\n") {
		t.Fatal("worktree not registered")
	}
	if e := os.Symlink(repo, alias); e != nil {
		t.Fatal(e)
	}
	pages := discoveryPages{{}, {{"main1", repo}, {"main2", repo}, {"link", alias}, {"tree1", tree}, {"tree2", tree}, {"unknown", ""}}}
	home := addDiscoveryHome(t, &cfg, "codex", pages)
	discoveryFile(t, filepath.Join(home, "hold"), "")
	f, _ := recoveryDaemon(t, cfg)
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	a.call(proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "manual alias", Cwd: repo}, nil)
	a.call(proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "linked alias", Cwd: tree}, nil)
	var pins proto.ProjectsResult
	a.call(proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: proto.ProjectRef{Name: "manual alias", Cwd: repo}, Pinned: true}, &pins)
	if len(pins.Projects) != 2 || !pins.Projects[0].Pinned || pins.Projects[0].Cwd != repo {
		t.Fatal(pins)
	}
	manifest := filepath.Join(cfg.StateDir, "projects.json")
	before, e := os.ReadFile(manifest)
	if e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(manifest)
	if e != nil {
		t.Fatal(e)
	}
	releaseDiscoveryPage(t, home)
	list := discoveryWait(t, a, func(l proto.SessionsListResult) bool {
		return discoveryStatus(l, "codex").Complete && len(l.Sessions) == 6
	})
	ids := discoveryIDs(t, list.Sessions)
	want := map[string]string{}
	for _, p := range pages[1] {
		want[p[0]] = p[1]
	}
	for _, s := range list.Sessions {
		cwd, ok := want[s.NativeID]
		if !ok || cwd != s.Cwd {
			t.Fatal(s)
		}
	}
	checkPeers := func() {
		t.Helper()
		var prev proto.DirsResult
		for i, w := range []*wire{a, b} {
			var dirs proto.DirsResult
			w.call(proto.MethodSessionsDirs, proto.DirsParams{}, &dirs)
			if len(dirs.Dirs) != 4 || dirs.Dirs[0] != repo || !slices.Contains(dirs.Dirs, tree) || !slices.Contains(dirs.Dirs, alias) || !slices.Contains(dirs.Dirs, "") {
				t.Fatal(dirs)
			}
			if i > 0 && !slices.Equal(prev.Dirs, dirs.Dirs) {
				t.Fatalf("different groups: %v / %v", prev, dirs)
			}
			prev = dirs
			l := discoveryList(w)
			if !reflect.DeepEqual(ids, discoveryIDs(t, l.Sessions)) {
				t.Fatal(l)
			}
			for _, s := range l.Sessions {
				if ids[s.NativeID] != s.LogicalID || want[s.NativeID] != s.Cwd {
					t.Fatalf("regrouped: %+v", s)
				}
			}
			for cwd, n := range map[string]int{repo: 2, tree: 2, alias: 1} {
				var page proto.SessionsListResult
				w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cwd}, &page)
				if len(discoveryIDs(t, page.Sessions)) != n {
					t.Fatal(cwd, page)
				}
				for _, s := range page.Sessions {
					if want[s.NativeID] != cwd || ids[s.NativeID] != s.LogicalID {
						t.Fatal(s)
					}
				}
			}
			var manual proto.ProjectsResult
			w.call(proto.MethodProjectsList, nil, &manual)
			if !reflect.DeepEqual(manual, pins) {
				t.Fatalf("pins or recency changed: %v", manual)
			}
		}
	}
	checkPeers()
	var opened proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: ids["tree1"]}, &opened)
	h := opened.Session.Session
	var models proto.ModelsResult
	a.call(proto.MethodSessionModels, proto.SessionRef{Session: h}, &models)
	if len(models.Routes) != 1 {
		t.Fatal(models)
	}
	route := models.Routes[0].RouteID
	var sel proto.SelectionResult
	a.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: h, RouteID: route, ExpectedSelectionVersion: &opened.Session.SelectionVersion}, &sel)
	git("worktree", "remove", tree)
	if _, e := os.Stat(tree); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("worktree still present: %v", e)
	}
	if err := a.wait(a.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: route, ExpectedSelectionVersion: &sel.SelectionVersion, OperationID: "after-remove", Intent: "next", Text: "must not run"}), nil); err == nil || err.Reason != "unlocated_cwd" {
		t.Fatalf("removed cwd submit: %v", err)
	}
	b.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: ids["tree2"]}, &opened)
	snap := b.snapshot(opened.Session.Session)
	if len(snap.Items) != 1 || snap.Items[0].Text != "history of tree2" {
		t.Fatalf("cold read after removal: %+v", snap.Items)
	}
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: ids["unknown"]}, &opened)
	if opened.Session.Cwd != "" || !opened.Session.ReadOnly {
		t.Fatal(opened)
	}
	if err := a.wait(a.send(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: opened.Session.Session, RouteID: route, ExpectedSelectionVersion: &opened.Session.SelectionVersion}), nil); err == nil || err.Reason != "unlocated_cwd" {
		t.Fatalf("unlocated selection: %v", err)
	}
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, proto.SubmitParams{Session: opened.Session.Session, RouteID: route, ExpectedSelectionVersion: &opened.Session.SelectionVersion, Intent: "next", OperationID: "unknown-cwd", Text: "must not run"})
	// Force a fresh, completed scan after the actual directory disappeared.
	discoveryFile(t, filepath.Join(home, "hold"), "")
	if e := os.Remove(filepath.Join(home, "entered")); e != nil && !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
	a.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	waitFor(t, 5*time.Second, "rescan entered native page two", func() bool { _, e := os.Stat(filepath.Join(home, "entered")); return e == nil })
	releaseDiscoveryPage(t, home)
	discoveryWait(t, b, func(l proto.SessionsListResult) bool { return discoveryStatus(l, "codex").Complete })
	checkPeers()
	noDiscoveryWriter(t, home)
	after, e := os.ReadFile(manifest)
	if e != nil {
		t.Fatal(e)
	}
	now, e := os.Stat(manifest)
	if e != nil || !os.SameFile(st, now) || !st.ModTime().Equal(now.ModTime()) || !bytes.Equal(before, after) {
		t.Fatalf("discovery rewrote the project manifest: %v", e)
	}
}

func TestMultiBackendDiscoveryAuthLossWire(t *testing.T) {
	cfg := newDiscoveryConfig(t)
	d := cfg.Cwd
	bad := addDiscoveryHome(t, &cfg, "expires", discoveryPages{{{"first", d}}, {{"prior", d}}})
	healthy := addDiscoveryHome(t, &cfg, "healthy", discoveryPages{{{"healthy-first", d}}, {}})
	f, _ := recoveryDaemon(t, cfg)
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	base := discoveryWait(t, a, func(l proto.SessionsListResult) bool {
		return len(l.Sessions) == 3 && discoveryStatus(l, "healthy").Complete && discoveryStatus(l, "expires").Complete
	})
	ids := discoveryIDs(t, base.Sessions)
	if ids["prior"] == "" {
		t.Fatal(base)
	}
	// While BOTH instances are scanning, only let the healthy second page reply.
	for _, home := range []string{bad, healthy} {
		discoveryFile(t, filepath.Join(home, "hold"), "")
	}
	discoveryFile(t, filepath.Join(bad, "denied"), "")
	writeJSON(t, filepath.Join(healthy, "pages"), discoveryPages{{{"healthy-first", d}}, {{"healthy-new", d}}})
	a.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	for _, home := range []string{bad, healthy} {
		waitFor(t, 5*time.Second, "second page reached", func() bool { _, e := os.Stat(filepath.Join(home, "entered")); return e == nil })
	}
	releaseDiscoveryPage(t, healthy)
	whileBlocked := discoveryWait(t, b, func(l proto.SessionsListResult) bool {
		return len(l.Sessions) == 4 && discoveryStatus(l, "healthy").Complete && discoveryStatus(l, "expires").Scanning && slices.ContainsFunc(l.Sessions, func(s proto.SessionSummary) bool { return s.NativeID == "healthy-new" && s.Source == "healthy" })
	})
	ids["healthy-new"] = discoveryIDs(t, whileBlocked.Sessions)["healthy-new"]
	releaseDiscoveryPage(t, bad)
	// Status is per source, not a targeted not-found or a claim about login.
	for _, w := range []*wire{a, b} {
		l := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return discoveryStatus(l, "expires").State == "incomplete" })
		failed := discoveryStatus(l, "expires")
		if failed.Complete || failed.Scanning || !discoveryStatus(l, "healthy").Complete || !reflect.DeepEqual(ids, discoveryIDs(t, l.Sessions)) {
			t.Fatal(l)
		}
		for _, s := range l.Sessions {
			if s.NativeID == "healthy-new" {
				continue
			}
			if s.LogicalID == "" || ids[s.NativeID] != s.LogicalID || s.Availability == "missing" {
				t.Fatal(s)
			}
			if s.NativeID == "prior" && s.Source != failed.Instance {
				t.Fatal("old row detached from scan error", s)
			}
		}
	}
	if _, e := os.Stat(filepath.Join(bad, "sent-auth-error")); e != nil {
		t.Fatalf("missing native page-two authentication failure: %v", e)
	}
	if e := os.Remove(filepath.Join(bad, "denied")); e != nil {
		t.Fatal(e)
	}
	b.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	l := discoveryWait(t, b, func(l proto.SessionsListResult) bool {
		return discoveryStatus(l, "expires").Complete && discoveryStatus(l, "healthy").Complete
	})
	if !reflect.DeepEqual(ids, discoveryIDs(t, l.Sessions)) || !slices.ContainsFunc(l.Sessions, func(s proto.SessionSummary) bool {
		return s.LogicalID == ids["prior"] && s.NativeID == "prior" && s.Availability == "available"
	}) {
		t.Fatal(l)
	}
	noDiscoveryWriter(t, bad)
	noDiscoveryWriter(t, healthy)
}
