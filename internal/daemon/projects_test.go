//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// fileProject is the on-disk shape of projects.json.
type fileProject struct {
	Name     string `json:"name"`
	Cwd      string `json:"cwd"`
	Pinned   bool   `json:"pinned,omitempty"`
	LastUsed uint64 `json:"lastUsed,omitempty"`
}

func projectRegistryFixture(t *testing.T) (fixture, string) {
	t.Helper()
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = filepath.Join(c.Cwd, "state") })
	path := filepath.Join(f.root, "state", "projects.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	return f, path
}

func requireProjectPush(t *testing.T, w *wire, want int, reply proto.ProjectsResult) {
	t.Helper()
	for {
		updates := decodedWireEvents[proto.ProjectsResult](t, w.events, proto.EventProjectsChanged)
		if len(updates) >= want {
			pushed := updates[len(updates)-1]
			require.Thatf(t, reflect.DeepEqual(pushed, reply), "broadcast %+v, want %+v", pushed, reply)
			return
		}
		w.read()
	}
}

func TestProjectsRejectAmbiguousAndUnreadableEdits(t *testing.T) {
	f, file := projectRegistryFixture(t)
	target := filepath.Join(f.root, "target")
	require.NoError(t, os.MkdirAll(filepath.Join(target, "nested"), 0700))
	require.NoError(t, os.Mkdir(filepath.Join(target, "chosen"), 0700))
	link := filepath.Join(f.root, "alias")
	require.NoError(t, os.Symlink(filepath.Join(target, "nested"), link))
	// The kernel resolves this to target/chosen. Clean resolves it to a
	// nonexistent sibling of target, which must not enter the registry.
	unclean := link + "/../chosen"
	_, err := os.Stat(unclean)
	require.NoError(t, err)
	ref := proto.ProjectRef{Name: "one", Cwd: f.root}
	seed := []fileProject{{Name: "one", Cwd: f.root}, {Name: "two", Cwd: f.root}, {Name: "one", Cwd: target}}
	for _, tc := range []struct {
		name, method, code string
		params             any
		ambiguous          bool
	}{
		{"duplicate", proto.MethodProjectsAdd, proto.CodeBadRequest, proto.ProjectAddParams{Name: " one ", Cwd: f.root + "/."}, false},
		{"collision", proto.MethodProjectsRename, proto.CodeBadRequest, proto.ProjectRenameParams{ProjectRef: ref, NewName: " two "}, false},
		{"ambiguousRegistry", proto.MethodProjectsAdd, proto.CodeBadRequest, proto.ProjectAddParams{Name: "three", Cwd: f.root}, true},
		{"ambiguous", proto.MethodProjectsDelete, proto.CodeBadRequest, ref, true},
		{"symlink", proto.MethodProjectsAdd, proto.CodeNotFound, proto.ProjectAddParams{Name: "chosen", Cwd: unclean}, false},
		{"escapedSize", proto.MethodProjectsRename, proto.CodeBadRequest, proto.ProjectRenameParams{ProjectRef: ref, NewName: strings.Repeat("<", (4<<20)/6)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projects := seed
			if tc.ambiguous {
				projects = append(slices.Clone(seed), fileProject{Name: ref.Name, Cwd: ref.Cwd, Pinned: true})
			}
			before, err := json.Marshal(projects)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, before, 0600))
			w := f.connect(t)
			e := w.wait(w.send(tc.method, tc.params), nil)
			after, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Thatf(t, e != nil && e.Code == tc.code && bytes.Equal(before, after), "error %v, expected %s and unchanged projects file, size %d -> %d", e, tc.code, len(before), len(after))
			if tc.ambiguous {
				w.fails(proto.CodeBadRequest, proto.MethodProjectsList, nil)
				listed, err := os.ReadFile(file)
				require.NoError(t, err)
				require.That(t, bytes.Equal(before, listed), "listing changed ambiguous rows")
			} else {
				list := callResult[proto.ProjectsResult](w, proto.MethodProjectsList, nil)
				require.That(t, len(list.Projects) == len(projects), "rejected edit changed project list")
			}
			require.That(t, !hasEvent(w.events, proto.EventProjectsChanged), "rejected edit emitted a change")
		})
	}
	t.Run("distinct", func(t *testing.T) {
		data, err := json.Marshal(seed)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(file, data, 0600))
		w := f.connect(t)
		w.call(proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "three", Cwd: f.root}, nil)
		w.call(proto.MethodProjectsRename, proto.ProjectRenameParams{ProjectRef: ref, NewName: ref.Name}, nil)
		list := callResult[proto.ProjectsResult](w, proto.MethodProjectsUse, ref)
		require.That(t, len(list.Projects) == 4 && list.Projects[0].Name == ref.Name && list.Projects[0].Cwd == ref.Cwd, "distinct pairs must stay addressable")
	})
}

func TestProjectsInStateDir(t *testing.T) {
	f, path := projectRegistryFixture(t)
	home := f.root // HOME is the fixture root, never the real one
	// A decoy where older Pi front ends kept their list: never read or written.
	decoy := filepath.Join(home, ".pi", "projects.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(decoy), 0700))
	require.NoError(t, os.WriteFile(decoy, []byte(`[{"name":"Decoy","cwd":"/decoy"}]`), 0600))
	// An indented file with a BOM is accepted.
	seed := []fileProject{{Name: "Alpha", Cwd: "/alpha", Pinned: true, LastUsed: 3}, {Name: "Beta", Cwd: "/beta", LastUsed: 7}}
	raw, _ := json.MarshalIndent(seed, "", "  ")
	require.NoError(t, os.WriteFile(path, append([]byte("\ufeff"), raw...), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(home, "gamma"), 0700))
	a, b := f.connect(t), f.connect(t)
	b.call(proto.MethodDaemonInfo, nil, nil)
	// Decode each reply into a fresh result: decoding reuses slice elements.
	r := callResult[proto.ProjectsResult](a, proto.MethodProjectsList, nil)
	if stringify(r.Projects) != stringify(seed) {
		t.Fatalf("list: %s", stringify(r.Projects))
	}
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "  Gamma ", Cwd: "~/gamma/"})
	gamma := proto.Project{Name: "Gamma", Cwd: filepath.Join(home, "gamma"), LastUsed: 8}
	// Replies are sorted: pinned first, then most recently used.
	require.Thatf(t, len(r.Projects) == 3 && r.Projects[1] == gamma && r.Projects[0].Name == "Alpha", "add: %+v", r.Projects)
	requireProjectPush(t, b, 1, r)
	beta := proto.ProjectRef{Name: "Beta", Cwd: "/beta"}
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsUse, beta)
	require.Thatf(t, r.Projects[1].LastUsed == 9, "use: %+v", r.Projects)
	gref := proto.ProjectRef{Name: "Gamma", Cwd: gamma.Cwd}
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsRename, proto.ProjectRenameParams{ProjectRef: gref, NewName: "Gamma 2"})
	gref.Name = "Gamma 2"
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: gref, Pinned: true})
	// Gamma 2 (used at 8) now sorts before Alpha (3) among the pinned.
	names := []string{r.Projects[0].Name, r.Projects[1].Name, r.Projects[2].Name}
	require.Thatf(t, reflect.DeepEqual(names, []string{"Gamma 2", "Alpha", "Beta"}) && r.Projects[0].Pinned, "pin moves across the pinned boundary: %+v", r.Projects)
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsDelete, proto.ProjectRef{Name: "Alpha", Cwd: "/alpha"})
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
	require.NoError(t, err)
	var back []fileProject
	require.NoError(t, json.Unmarshal(data, &back))
	want := []fileProject{{Name: "Gamma 2", Cwd: gamma.Cwd, Pinned: true, LastUsed: 8}, {Name: "Beta", Cwd: "/beta", LastUsed: 9}}
	require.Thatf(t, reflect.DeepEqual(back, want) && strings.HasPrefix(string(data), "[\n  {"), "file: %s", data)
	_, err = os.Stat(path + ".lock")
	require.That(t, err == nil, "lock file not used: ", err)
	final := callResult[proto.ProjectsResult](a, proto.MethodProjectsList, nil)
	if stringify(final.Projects) != stringify(want) {
		t.Fatalf("list: %s", stringify(final.Projects))
	}
	st, err := os.Stat(path)
	require.Thatf(t, err == nil && st.Mode().Perm() == 0600, "projects.json mode: %v %v", st, err)
	d, err := os.ReadFile(decoy)
	require.Thatf(t, err == nil && string(d) == `[{"name":"Decoy","cwd":"/decoy"}]`, "decoy touched: %q %v", d, err)
	_, err = os.Stat(decoy + ".lock")
	require.That(t, os.IsNotExist(err), "lock taken beside the decoy: ", err)
}

// Every reply and projects.changed use one stable order (pinned first, then
// LastUsed descending, ties in file order) while projects.json keeps its own.
func TestProjectsSortedByRecentUse(t *testing.T) {
	f, path := projectRegistryFixture(t)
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
	require.NoError(t, os.WriteFile(path, raw, 0600))
	checkOrder := func(r proto.ProjectsResult, want ...string) {
		t.Helper()
		got := make([]string, len(r.Projects))
		for i, p := range r.Projects {
			got[i] = p.Name
		}
		require.Thatf(t, slices.Equal(got, want), "order %v, want %v", got, want)
	}
	onDisk := func() []fileProject {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var back []fileProject
		require.NoError(t, json.Unmarshal(data, &back))
		return back
	}
	a, b := f.connect(t), f.connect(t)
	b.call(proto.MethodDaemonInfo, nil, nil)
	r := callResult[proto.ProjectsResult](a, proto.MethodProjectsList, nil)
	checkOrder(r, "PinHigh", "PinLow", "TieA", "TieB", "Old", "Zero1", "Zero2")
	require.That(t, reflect.DeepEqual(onDisk(), seed), "listing changed the file")

	// use: the project moves to the front of its group in both clients;
	// only its LastUsed changes on disk, not the file's order.
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsUse, proto.ProjectRef{Name: "Zero2", Cwd: "/z2"})
	checkOrder(r, "PinHigh", "PinLow", "Zero2", "TieA", "TieB", "Old", "Zero1")
	require.That(t, r.Projects[2].LastUsed == 7, r.Projects)
	requireProjectPush(t, b, 1, r)
	disk := slices.Clone(seed)
	disk[3].LastUsed = 7
	if !reflect.DeepEqual(onDisk(), disk) {
		t.Fatalf("use reordered the file: %+v", onDisk())
	}

	// use on a pinned project keeps the pinned group first.
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsUse, proto.ProjectRef{Name: "PinLow", Cwd: "/pl"})
	checkOrder(r, "PinLow", "PinHigh", "Zero2", "TieA", "TieB", "Old", "Zero1")
	requireProjectPush(t, b, 2, r)

	// pin: an unpinned project joins the pinned group by its LastUsed.
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: proto.ProjectRef{Name: "Old", Cwd: "/old"}, Pinned: true})
	checkOrder(r, "PinLow", "PinHigh", "Old", "Zero2", "TieA", "TieB", "Zero1")
	// unpin: back among the unpinned, by LastUsed.
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: proto.ProjectRef{Name: "PinHigh", Cwd: "/ph"}, Pinned: false})
	checkOrder(r, "PinLow", "Old", "Zero2", "PinHigh", "TieA", "TieB", "Zero1")
	requireProjectPush(t, b, 4, r)
	list := callResult[proto.ProjectsResult](b, proto.MethodProjectsList, nil)
	require.Thatf(t, reflect.DeepEqual(list, r), "list after edits %+v, reply %+v", list, r)
}

// Without a state directory the list lives in a private temporary directory
// removed on Close; HOME and the working directory stay untouched.
func TestProjectsWithoutStateDir(t *testing.T) {
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = "" })
	home := f.root
	a := f.connect(t)
	r := callResult[proto.ProjectsResult](a, proto.MethodProjectsList, nil)
	require.Thatf(t, len(r.Projects) == 0, "list: %+v", r.Projects)
	r = callResult[proto.ProjectsResult](a, proto.MethodProjectsAdd, proto.ProjectAddParams{Name: "Home", Cwd: home})
	require.Thatf(t, len(r.Projects) == 1, "add: %+v", r.Projects)
	temp := f.s.ProjectsTemp()
	require.Thatf(t, temp != "" && !strings.HasPrefix(temp, home), "temporary project directory %q", temp)
	_, err := os.Stat(filepath.Join(temp, "projects.json"))
	require.That(t, err == nil, err)
	f.s.Close()
	_, err = os.Stat(temp)
	require.Thatf(t, os.IsNotExist(err), "temporary project directory left: %v", err)
	for _, p := range []string{filepath.Join(home, ".pi"), filepath.Join(home, "projects.json"), filepath.Join(home, "state")} {
		_, err := os.Stat(p)
		require.Thatf(t, os.IsNotExist(err), "%s created: %v", p, err)
	}
}
