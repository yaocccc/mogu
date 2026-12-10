//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

// fileProject is the on-disk shape of projects.json.
type fileProject struct {
	Name     string `json:"name"`
	Cwd      string `json:"cwd"`
	Pinned   bool   `json:"pinned,omitempty"`
	LastUsed uint64 `json:"lastUsed,omitempty"`
}

func TestProjectsInStateDir(t *testing.T) {
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = filepath.Join(c.Cwd, "state") })
	home := f.root // HOME is the fixture root, never the real one
	path := filepath.Join(home, "state", "projects.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	// A decoy where older Pi front ends kept their list: never read or written.
	decoy := filepath.Join(home, ".pi", "projects.json")
	if err := os.MkdirAll(filepath.Dir(decoy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(decoy, []byte(`[{"name":"Decoy","cwd":"/decoy"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	// An indented file with a BOM is accepted.
	seed := []fileProject{{Name: "Alpha", Cwd: "/alpha", Pinned: true, LastUsed: 3}, {Name: "Beta", Cwd: "/beta", LastUsed: 7}}
	raw, _ := json.MarshalIndent(seed, "", "  ")
	if err := os.WriteFile(path, append([]byte("\ufeff"), raw...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "gamma"), 0700); err != nil {
		t.Fatal(err)
	}
	a, b := f.connect(t), f.connect(t)
	b.call(proto.MethodDaemonInfo, nil, nil)
	var r proto.ProjectsResult
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsList, nil, &r)
	if stringify(r.Projects) != stringify(seed) {
		t.Fatalf("list: %s", stringify(r.Projects))
	}
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "  Gamma ", Cwd: "~/gamma/"}, &r)
	gamma := proto.Project{Name: "Gamma", Cwd: filepath.Join(home, "gamma"), LastUsed: 8}
	// Replies are sorted: pinned first, then most recently used.
	if len(r.Projects) != 3 || r.Projects[1] != gamma || r.Projects[0].Name != "Alpha" {
		t.Fatalf("add: %+v", r.Projects)
	}
	for !hasEvent(b.events, proto.EventProjectsChanged) {
		b.read()
	}
	var pushed proto.ProjectsResult
	for _, ev := range b.events {
		if ev.Event == proto.EventProjectsChanged {
			_ = json.Unmarshal(ev.Data, &pushed)
		}
	}
	if !reflect.DeepEqual(pushed, r) {
		t.Fatalf("broadcast %+v", pushed)
	}
	beta := proto.ProjectRef{Name: "Beta", Cwd: "/beta"}
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsUse, beta, &r)
	if r.Projects[1].LastUsed != 9 {
		t.Fatalf("use: %+v", r.Projects)
	}
	gref := proto.ProjectRef{Name: "Gamma", Cwd: gamma.Cwd}
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsRename, proto.ProjectRenameParams{ProjectRef: gref, NewName: "Gamma 2"}, &r)
	gref.Name = "Gamma 2"
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: gref, Pinned: true}, &r)
	// Gamma 2 (used at 8) now sorts before Alpha (3) among the pinned.
	if names := []string{r.Projects[0].Name, r.Projects[1].Name, r.Projects[2].Name}; !reflect.DeepEqual(names, []string{"Gamma 2", "Alpha", "Beta"}) || !r.Projects[0].Pinned {
		t.Fatalf("pin moves across the pinned boundary: %+v", r.Projects)
	}
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsDelete, proto.ProjectRef{Name: "Alpha", Cwd: "/alpha"}, &r)
	// Invalid input and stale references change nothing.
	a.fails(proto.CodeBadRequest, proto.MethodProjectsAdd, proto.ProjectAddParams{Name: " ", Cwd: home})
	a.fails(proto.CodeBadRequest, proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "two\nlines", Cwd: home})
	a.fails(proto.CodeBadRequest, proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "rel", Cwd: "gamma"})
	a.fails(proto.CodeNotFound, proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "gone", Cwd: "/does/not/exist"})
	a.fails(proto.CodeBadRequest, proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "file", Cwd: path})
	a.fails(proto.CodeNotFound, proto.MethodProjectsUse, proto.ProjectRef{Name: "Alpha", Cwd: "/alpha"})
	a.fails(proto.CodeNotFound, proto.MethodProjectsRename, proto.ProjectRenameParams{ProjectRef: proto.ProjectRef{Name: "Alpha", Cwd: "/alpha"}, NewName: "x"})
	a.fails(proto.CodeBadRequest, proto.MethodProjectsRename, proto.ProjectRenameParams{ProjectRef: beta, NewName: ""})
	// What is left on disk.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var back []fileProject
	if err = json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	want := []fileProject{{Name: "Gamma 2", Cwd: gamma.Cwd, Pinned: true, LastUsed: 8}, {Name: "Beta", Cwd: "/beta", LastUsed: 9}}
	if !reflect.DeepEqual(back, want) || !strings.HasPrefix(string(data), "[\n  {") {
		t.Fatalf("file: %s", data)
	}
	if _, err = os.Stat(path + ".lock"); err != nil {
		t.Fatal("lock file not used: ", err)
	}
	var final proto.ProjectsResult // fresh: decoding reuses slice elements
	a.call(proto.MethodProjectsList, nil, &final)
	if stringify(final.Projects) != stringify(want) {
		t.Fatalf("list: %s", stringify(final.Projects))
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("projects.json mode: %v %v", st, err)
	}
	if d, err := os.ReadFile(decoy); err != nil || string(d) != `[{"name":"Decoy","cwd":"/decoy"}]` {
		t.Fatalf("decoy touched: %q %v", d, err)
	}
	if _, err := os.Stat(decoy + ".lock"); !os.IsNotExist(err) {
		t.Fatal("lock taken beside the decoy: ", err)
	}
}

// Every reply and projects.changed use one stable order (pinned first, then
// LastUsed descending, ties in file order) while projects.json keeps its own.
func TestProjectsSortedByRecentUse(t *testing.T) {
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = filepath.Join(c.Cwd, "state") })
	path := filepath.Join(f.root, "state", "projects.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	seed := []fileProject{
		{Name: "Zero1", Cwd: "/z1"},
		{Name: "Old", Cwd: "/old", LastUsed: 2},
		{Name: "PinLow", Cwd: "/pl", Pinned: true, LastUsed: 1},
		{Name: "Zero2", Cwd: "/z2"},
		{Name: "TieA", Cwd: "/ta", LastUsed: 5},
		{Name: "PinHigh", Cwd: "/ph", Pinned: true, LastUsed: 6},
		{Name: "TieB", Cwd: "/tb", LastUsed: 5},
	}
	raw, _ := json.MarshalIndent(seed, "", "  ")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	names := func(ps []proto.Project) []string {
		out := make([]string, len(ps))
		for i, p := range ps {
			out[i] = p.Name
		}
		return out
	}
	onDisk := func() []fileProject {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var back []fileProject
		if err = json.Unmarshal(data, &back); err != nil {
			t.Fatal(err)
		}
		return back
	}
	lastPushed := func(c *wire, want int) proto.ProjectsResult {
		t.Helper()
		for {
			var got proto.ProjectsResult
			n := 0
			for _, ev := range c.events {
				if ev.Event == proto.EventProjectsChanged {
					n++
					got = proto.ProjectsResult{}
					_ = json.Unmarshal(ev.Data, &got)
				}
			}
			if n >= want {
				return got
			}
			c.read()
		}
	}
	a, b := f.connect(t), f.connect(t)
	b.call(proto.MethodDaemonInfo, nil, nil)
	var r proto.ProjectsResult
	a.call(proto.MethodProjectsList, nil, &r)
	want := []string{"PinHigh", "PinLow", "TieA", "TieB", "Old", "Zero1", "Zero2"}
	if got := names(r.Projects); !reflect.DeepEqual(got, want) {
		t.Fatalf("list order %v, want %v", got, want)
	}
	if !reflect.DeepEqual(onDisk(), seed) {
		t.Fatal("listing changed the file")
	}

	// use: the project moves to the front of its group in both clients;
	// only its LastUsed changes on disk, not the file's order.
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsUse, proto.ProjectRef{Name: "Zero2", Cwd: "/z2"}, &r)
	want = []string{"PinHigh", "PinLow", "Zero2", "TieA", "TieB", "Old", "Zero1"}
	if got := names(r.Projects); !reflect.DeepEqual(got, want) || r.Projects[2].LastUsed != 7 {
		t.Fatalf("use order %v, want %v (%+v)", got, want, r.Projects)
	}
	if pushed := lastPushed(b, 1); !reflect.DeepEqual(pushed, r) {
		t.Fatalf("other client got %v", names(pushed.Projects))
	}
	disk := slices.Clone(seed)
	disk[3].LastUsed = 7
	if !reflect.DeepEqual(onDisk(), disk) {
		t.Fatalf("use reordered the file: %+v", onDisk())
	}

	// use on a pinned project keeps the pinned group first.
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsUse, proto.ProjectRef{Name: "PinLow", Cwd: "/pl"}, &r)
	want = []string{"PinLow", "PinHigh", "Zero2", "TieA", "TieB", "Old", "Zero1"}
	if got := names(r.Projects); !reflect.DeepEqual(got, want) {
		t.Fatalf("pinned use order %v, want %v", got, want)
	}
	if pushed := lastPushed(b, 2); !reflect.DeepEqual(pushed, r) {
		t.Fatalf("other client got %v", names(pushed.Projects))
	}

	// pin: an unpinned project joins the pinned group by its LastUsed.
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: proto.ProjectRef{Name: "Old", Cwd: "/old"}, Pinned: true}, &r)
	want = []string{"PinLow", "PinHigh", "Old", "Zero2", "TieA", "TieB", "Zero1"}
	if got := names(r.Projects); !reflect.DeepEqual(got, want) {
		t.Fatalf("pin order %v, want %v", got, want)
	}
	// unpin: back among the unpinned, by LastUsed.
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: proto.ProjectRef{Name: "PinHigh", Cwd: "/ph"}, Pinned: false}, &r)
	want = []string{"PinLow", "Old", "Zero2", "PinHigh", "TieA", "TieB", "Zero1"}
	if got := names(r.Projects); !reflect.DeepEqual(got, want) {
		t.Fatalf("unpin order %v, want %v", got, want)
	}
	if pushed := lastPushed(b, 4); !reflect.DeepEqual(pushed, r) {
		t.Fatalf("other client got %v", names(pushed.Projects))
	}
	var list proto.ProjectsResult
	b.call(proto.MethodProjectsList, nil, &list)
	if !reflect.DeepEqual(list, r) {
		t.Fatalf("list after edits %v, reply %v", names(list.Projects), names(r.Projects))
	}
}

// Without a state directory the list lives in a private temporary directory
// removed on Close; HOME and the working directory stay untouched.
func TestProjectsWithoutStateDir(t *testing.T) {
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = "" })
	home := f.root
	a := f.connect(t)
	var r proto.ProjectsResult
	a.call(proto.MethodProjectsList, nil, &r)
	if len(r.Projects) != 0 {
		t.Fatalf("list: %+v", r.Projects)
	}
	r = proto.ProjectsResult{}
	a.call(proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "Home", Cwd: home}, &r)
	if len(r.Projects) != 1 {
		t.Fatalf("add: %+v", r.Projects)
	}
	temp := f.s.ProjectsTemp()
	if temp == "" || strings.HasPrefix(temp, home) {
		t.Fatalf("temporary project directory %q", temp)
	}
	if _, err := os.Stat(filepath.Join(temp, "projects.json")); err != nil {
		t.Fatal(err)
	}
	f.s.Close()
	if _, err := os.Stat(temp); !os.IsNotExist(err) {
		t.Fatalf("temporary project directory left: %v", err)
	}
	for _, p := range []string{filepath.Join(home, ".pi"), filepath.Join(home, "projects.json"), filepath.Join(home, "state")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s created: %v", p, err)
		}
	}
}
