package daemon

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

// The project list is Mogu's own registry: projects.json in the daemon's
// state directory, guarded by a flock on projects.json.lock and replaced
// atomically. Ordering and the LastUsed sequence follow pi-goui
// internal/core/config/projects.go. Every read goes to disk because another
// daemon sharing the state directory may have changed it.

const projectFileName = "projects.json"

// projectFile returns the list's path. Without a configured state directory
// (tests) the list lives in a private temporary directory removed on Close,
// created on the first edit only (create); never in HOME or the working
// directory. Callers hold s.projectsMu.
func (s *Server) projectFile(create bool) (string, error) {
	if s.cfg.StateDir != "" {
		dir, err := filepath.Abs(s.cfg.StateDir)
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, projectFileName), nil
	}
	if s.projectsTemp == "" {
		if !create {
			return "", nil
		}
		dir, err := os.MkdirTemp("", "mogu-projects-*")
		if err != nil {
			return "", err
		}
		s.projectsTemp = dir
	}
	return filepath.Join(s.projectsTemp, projectFileName), nil
}

// removeProjectsTemp deletes the temporary project directory, if any.
func (s *Server) removeProjectsTemp() {
	s.projectsMu.Lock()
	defer s.projectsMu.Unlock()
	if s.projectsTemp != "" {
		_ = os.RemoveAll(s.projectsTemp)
		s.projectsTemp = ""
	}
}

const projectFileLimit = 4 << 20

func readProjects(path string) ([]proto.Project, error) {
	var projects []proto.Project
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return []proto.Project{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > projectFileLimit {
		return nil, fmt.Errorf("%s: not a regular file of at most %d bytes", path, projectFileLimit)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []proto.Project{}, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &projects); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// Reject ambiguous references before listing or editing any row.
	seen := make(map[proto.ProjectRef]bool, len(projects))
	for _, p := range projects {
		ref := proto.ProjectRef{Name: p.Name, Cwd: p.Cwd}
		if seen[ref] {
			return nil, problem(proto.CodeBadRequest, "ambiguous project reference")
		}
		seen[ref] = true
	}
	return nonNilJSONSlice(projects), nil
}

// writeProjects replaces the file atomically, like pi-goui writeFrontendJSON.
func writeProjects(path string, projects []proto.Project) error {
	err := statefile.WriteOptions{Pattern: ".projects-*.json"}.WriteJSON(path, projectFileLimit, projects)
	if errors.Is(err, statefile.ErrTooLarge) {
		return problem(proto.CodeBadRequest, "project list exceeds 4 MiB")
	}
	return err
}

// editProjects runs edit on the current list under the shared lock and
// writes the result. edit returns false to leave the file untouched.
func (s *Server) editProjects(edit func([]proto.Project) ([]proto.Project, bool, error)) (projects []proto.Project, err error) {
	s.projectsMu.Lock()
	defer s.projectsMu.Unlock()
	path, err := s.projectFile(true)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	release, err := statefile.LockPreferences(path + ".lock")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, release()) }()
	if projects, err = readProjects(path); err != nil {
		return nil, err
	}
	projects, write, err := edit(projects)
	if err == nil && write {
		err = writeProjects(path, projects)
	}
	if err != nil {
		return nil, err
	}
	// Announce while still holding projectsMu: two edits in this daemon are
	// then broadcast in the order they were written, never older-last.
	projects = sortedProjects(projects)
	s.broadcast(proto.EventProjectsChanged, proto.ProjectsResult{Projects: projects})
	return projects, nil
}

// Sort only after the file has been written. Equal timestamps retain file order.
func sortedProjects(projects []proto.Project) []proto.Project {
	slices.SortStableFunc(projects, func(a, b proto.Project) int {
		if a.Pinned == b.Pinned {
			return cmp.Compare(b.LastUsed, a.LastUsed)
		}
		if a.Pinned {
			return -1
		}
		return 1
	})
	return projects
}

// touchProject gives index the next LastUsed sequence, as pi-goui does.
func touchProject(projects []proto.Project, index int) error {
	var last uint64
	for _, p := range projects {
		last = max(last, p.LastUsed)
	}
	if last == ^uint64(0) {
		return errors.New("project sequence exhausted")
	}
	projects[index].LastUsed = last + 1
	return nil
}

func projectName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || strings.ContainsAny(raw, "\r\n") {
		return "", problem(proto.CodeBadRequest, "project name required (one line)")
	}
	return name, nil
}

// projectDir resolves a typed directory: absolute or "~"-prefixed, existing.
func (s *Server) projectDir(value string) (string, error) {
	path := strings.TrimSpace(value)
	if path == "" {
		return "", problem(proto.CodeBadRequest, "project directory required")
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		path = filepath.Join(s.info.Home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		return "", problem(proto.CodeBadRequest, "expected absolute directory path")
	}
	// Check exactly the path that will be stored, even across symlink/..
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", problem(proto.CodeBadRequest, "not a directory: "+path)
	}
	return path, nil
}

func (s *Server) listProjects() ([]proto.Project, error) {
	s.projectsMu.Lock()
	defer s.projectsMu.Unlock()
	path, err := s.projectFile(false)
	if err != nil || path == "" {
		return []proto.Project{}, err
	}
	projects, err := readProjects(path)
	return sortedProjects(projects), err
}

func (s *Server) projects(f proto.Frame) (proto.ProjectsResult, error) {
	if f.Method == proto.MethodProjectsList {
		projects, err := s.listProjects()
		return proto.ProjectsResult{Projects: projects}, err
	}
	// Decode only the fields defined for this method. Extra fields (even
	// of a different type) must not change how another method is parsed.
	var ref proto.ProjectRef
	var rename proto.ProjectRenameParams
	var pin proto.ProjectPinParams
	var err error
	switch f.Method {
	case proto.MethodProjectsRename:
		err = decode(f.Params, &rename)
		ref = rename.ProjectRef
		if err == nil {
			rename.NewName, err = projectName(rename.NewName)
		}
	case proto.MethodProjectsPin:
		err = decode(f.Params, &pin)
		ref = pin.ProjectRef
	case proto.MethodProjectsAdd:
		var add proto.ProjectAddParams
		if err = decode(f.Params, &add); err == nil {
			ref.Name, err = projectName(add.Name)
		}
		if err == nil {
			ref.Cwd, err = s.projectDir(add.Cwd)
		}
	default:
		err = decode(f.Params, &ref)
	}
	if err != nil {
		return proto.ProjectsResult{}, err
	}

	projects, err := s.editProjects(func(list []proto.Project) ([]proto.Project, bool, error) {
		i, collision := -1, false
		for j, p := range list {
			if p.Cwd != ref.Cwd {
				continue
			}
			if p.Name == ref.Name {
				i = j
			} else if f.Method == proto.MethodProjectsRename && p.Name == rename.NewName {
				collision = true
			}
		}
		if i >= 0 && (f.Method == proto.MethodProjectsAdd || collision) {
			return nil, false, problem(proto.CodeBadRequest, "project already exists in this directory")
		}
		if f.Method == proto.MethodProjectsAdd {
			list = append(list, proto.Project{Name: ref.Name, Cwd: ref.Cwd})
			return list, true, touchProject(list, len(list)-1)
		}
		if i < 0 {
			return nil, false, problem(proto.CodeNotFound, "project not found; the list has changed")
		}
		switch f.Method {
		case proto.MethodProjectsUse:
			return list, true, touchProject(list, i)
		case proto.MethodProjectsDelete:
			return slices.Delete(list, i, i+1), true, nil
		case proto.MethodProjectsRename:
			list[i].Name = rename.NewName
		case proto.MethodProjectsPin:
			p := list[i]
			if p.Pinned == pin.Pinned {
				return list, false, nil
			}
			// Move just the target across the pinned/unpinned boundary.
			p.Pinned = pin.Pinned
			list = slices.Delete(list, i, i+1)
			next := 0
			for next < len(list) && list[next].Pinned {
				next++
			}
			list = slices.Insert(list, next, p)
		}
		return list, true, nil
	})
	return proto.ProjectsResult{Projects: projects}, err
}
