//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func TestMultiBackendLogicalPiSourceAndProject(t *testing.T) {
	f := setup(t, 0)
	legacy, logical := f.connect(t), f.connect(t)
	enableLogical(logical)
	i := legacy.create() // sandbox fake RPC writes the fixture's first turn
	var open proto.SessionOpened
	logical.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &open)
	id := open.Session.LogicalID
	if id == "" || open.Session.Source != "pi" || open.Session.Session != i.Session {
		t.Fatal("did not adopt live Pi handle", open)
	}
	ref := proto.SessionRef{Session: i.Session}
	logical.snapshot(i.Session)
	var live proto.SessionsLive
	logical.call(proto.MethodSessionsLive, nil, &live)
	if len(live.Sessions) != 1 || live.Sessions[0].LogicalID != id || live.Sessions[0].Source != "pi" {
		t.Fatal(live)
	}
	legacy.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "Native title"}, nil)
	logical.call(proto.MethodProjectsAdd, proto.ProjectAddParams{Cwd: f.root, Name: "Project alias"}, nil)
	var manual proto.ProjectsResult
	logical.call(proto.MethodProjectsPin, proto.ProjectPinParams{ProjectRef: proto.ProjectRef{Cwd: f.root, Name: "Project alias"}, Pinned: true}, &manual)
	legacy.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	for _, w := range []*wire{logical, legacy} {
		var empty proto.SessionsLive
		w.call(proto.MethodSessionsLive, nil, &empty)
		if len(empty.Sessions) != 0 {
			t.Fatal(empty)
		}
	}
	s := logical.snapshot(ref.Session)
	if s.Meta.Phase != proto.PhaseCold || s.Meta.Name != "Native title" || s.Meta.Source != "pi" || s.Meta.LogicalID != id || s.Meta.Cwd != f.root {
		t.Fatal(s.Meta)
	}
	var ls proto.SessionsListResult
	logical.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root, Refresh: true}, &ls)
	if len(ls.Sessions) != 1 || ls.Sessions[0].LogicalID != id || ls.Sessions[0].Session != "" || ls.Sessions[0].Name != "Native title" {
		t.Fatal(ls)
	}
	var dirs proto.DirsResult
	logical.call(proto.MethodSessionsDirs, nil, &dirs)
	var after proto.ProjectsResult
	logical.call(proto.MethodProjectsList, nil, &after)
	if !slices.Equal(dirs.Dirs, []string{f.root}) || !slices.Equal(after.Projects, manual.Projects) {
		t.Fatal(dirs, after, manual)
	}
	// Simulate external metadata drift with the writer already stopped: the
	// same native ID and inode must not authorize resuming in another CWD.
	raw, err := os.ReadFile(i.File)
	if err != nil {
		t.Fatal(err)
	}
	line, entries, ok := bytes.Cut(raw, []byte{'\n'})
	var header map[string]any
	if !ok || json.Unmarshal(line, &header) != nil {
		t.Fatal("missing sandbox header")
	}
	other := filepath.Join(f.root, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	header["cwd"] = other
	line, err = json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(i.File, append(append(line, '\n'), entries...), 0600); err != nil {
		t.Fatal(err)
	}
	before := starts(t, f.root)
	logical.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	logical.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id})
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionModels, ref)
	if before != starts(t, f.root) {
		t.Fatal("project drift started a writer")
	}
}
