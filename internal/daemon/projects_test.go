//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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
	if len(r.Projects) != 3 || r.Projects[2] != gamma {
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
	if names := []string{r.Projects[0].Name, r.Projects[1].Name, r.Projects[2].Name}; !reflect.DeepEqual(names, []string{"Alpha", "Gamma 2", "Beta"}) || !r.Projects[1].Pinned {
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
