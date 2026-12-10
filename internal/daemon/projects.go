package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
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
	if err = json.Unmarshal([]byte(strings.TrimPrefix(string(data), "\ufeff")), &projects); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if projects == nil {
		projects = []proto.Project{}
	}
	return projects, nil
}

// writeProjects replaces the file atomically, like pi-goui writeFrontendJSON.
func writeProjects(path string, projects []proto.Project) error {
	data, err := json.MarshalIndent(projects, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".projects-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

const projectLockWait = 2 * time.Second

func retryProjectLock(path string, try func() error, busy func(error) bool) error {
	deadline := time.Now().Add(projectLockWait)
	for {
		err := try()
		if err == nil {
			return nil
		}
		remaining := time.Until(deadline)
		if !busy(err) || remaining <= 0 {
			return fmt.Errorf("acquiring preferences lock %s: %w", path, err)
		}
		time.Sleep(min(20*time.Millisecond, remaining))
	}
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
	release, err := lockProjects(path + ".lock")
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
	s.mu.Lock()
	s.broadcastLocked(event(proto.EventProjectsChanged, proto.ProjectsResult{Projects: projects}))
	s.mu.Unlock()
	return projects, nil
}

// sortedProjects is the order every reply and projects.changed use: pinned
// projects first, then most recently used first; equal LastUsed values keep
// the file's order. It sorts a copy, so projects.json keeps its own order.
func sortedProjects(projects []proto.Project) []proto.Project {
	out := slices.Clone(projects)
	if out == nil {
		out = []proto.Project{}
	}
	slices.SortStableFunc(out, func(a, b proto.Project) int {
		switch {
		case a.Pinned != b.Pinned:
			if a.Pinned {
				return -1
			}
			return 1
		case a.LastUsed > b.LastUsed:
			return -1
		case a.LastUsed < b.LastUsed:
			return 1
		}
		return 0
	})
	return out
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
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", problem(proto.CodeBadRequest, "not a directory: "+path)
	}
	return filepath.Clean(path), nil
}

func findProject(projects []proto.Project, ref proto.ProjectRef) (int, error) {
	i := slices.IndexFunc(projects, func(p proto.Project) bool { return p.Name == ref.Name && p.Cwd == ref.Cwd })
	if i < 0 {
		return -1, problem(proto.CodeNotFound, "project not found; the list has changed")
	}
	return i, nil
}

func (s *Server) projects(f proto.Frame) (any, error) {
	var projects []proto.Project
	var err error
	switch f.Method {
	case proto.MethodProjectsList:
		s.projectsMu.Lock()
		path, e := s.projectFile(false)
		if e != nil || path == "" {
			s.projectsMu.Unlock()
			return proto.ProjectsResult{Projects: []proto.Project{}}, e
		}
		projects, err = readProjects(path)
		s.projectsMu.Unlock()
		if err != nil {
			return nil, err
		}
		return proto.ProjectsResult{Projects: sortedProjects(projects)}, nil
	case proto.MethodProjectsAdd:
		var v proto.ProjectAddParams
		if err = decode(f.Params, &v); err != nil {
			return nil, err
		}
		name, e := projectName(v.Name)
		if e != nil {
			return nil, e
		}
		cwd, e := s.projectDir(v.Cwd)
		if e != nil {
			return nil, e
		}
		projects, err = s.editProjects(func(list []proto.Project) ([]proto.Project, bool, error) {
			list = append(list, proto.Project{Name: name, Cwd: cwd})
			return list, true, touchProject(list, len(list)-1)
		})
	case proto.MethodProjectsUse, proto.MethodProjectsDelete:
		var v proto.ProjectRef
		if err = decode(f.Params, &v); err != nil {
			return nil, err
		}
		del := f.Method == proto.MethodProjectsDelete
		projects, err = s.editProjects(func(list []proto.Project) ([]proto.Project, bool, error) {
			i, err := findProject(list, v)
			if err != nil {
				return nil, false, err
			}
			if del {
				return slices.Delete(list, i, i+1), true, nil
			}
			return list, true, touchProject(list, i)
		})
	case proto.MethodProjectsRename:
		var v proto.ProjectRenameParams
		if err = decode(f.Params, &v); err != nil {
			return nil, err
		}
		name, e := projectName(v.NewName)
		if e != nil {
			return nil, e
		}
		projects, err = s.editProjects(func(list []proto.Project) ([]proto.Project, bool, error) {
			i, err := findProject(list, v.ProjectRef)
			if err != nil {
				return nil, false, err
			}
			list[i].Name = name
			return list, true, nil
		})
	case proto.MethodProjectsPin:
		var v proto.ProjectPinParams
		if err = decode(f.Params, &v); err != nil {
			return nil, err
		}
		projects, err = s.editProjects(func(list []proto.Project) ([]proto.Project, bool, error) {
			i, err := findProject(list, v.ProjectRef)
			if err != nil {
				return nil, false, err
			}
			if list[i].Pinned == v.Pinned {
				return list, false, nil
			}
			// Move just the target across the pinned/unpinned boundary.
			p := list[i]
			p.Pinned = v.Pinned
			list = slices.Delete(list, i, i+1)
			next := 0
			for next < len(list) && list[next].Pinned {
				next++
			}
			return slices.Insert(list, next, p), true, nil
		})
	}
	if err != nil {
		return nil, err
	}
	return proto.ProjectsResult{Projects: projects}, nil // sorted and announced by editProjects
}
