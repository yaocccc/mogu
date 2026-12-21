package daemon

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/quota"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

const (
	backendToolsFile  = "backend-tools.json"
	backendToolsLimit = 1 << 20
	maxDisabledTools  = 128
)

var backendToolName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`)

func acceptsTool(factory backend.Factory, name string) bool {
	return factory.CustomNames || slices.Contains(factory.Tools, name)
}

// A configured ID can be reassigned to a different adapter. Keep both
// preferences, including rows not represented in the current registry.
type backendToolKey struct {
	InstanceID string `json:"instanceId"`
	Kind       string `json:"kind"`
}

type savedBackendTools struct {
	backendToolKey
	Disabled []string `json:"disabledTools"`
}

type backendToolState struct {
	Instances []savedBackendTools `json:"instances"`
	index     map[backendToolKey]int
}

func (s *Server) readBackendTools() (backendToolState, error) {
	state := backendToolState{index: make(map[backendToolKey]int)}
	if s.cfg.StateDir == "" {
		return state, nil
	}
	invalid := problem(proto.CodeUnavailable, "invalid or unreadable backend-tools.json")
	var raw json.RawMessage
	err := statefile.ReadJSON(filepath.Join(s.cfg.StateDir, backendToolsFile), backendToolsLimit, quota.PrivateMode, &raw)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || configShape(json.NewDecoder(bytes.NewReader(raw)), 0) != nil || dec.Decode(&state) != nil || state.Instances == nil {
		return backendToolState{}, invalid
	}
	for i, row := range state.Instances {
		_, duplicate := state.index[row.backendToolKey]
		if duplicate || !backendID.MatchString(row.InstanceID) || !backendID.MatchString(row.Kind) || row.Disabled == nil || len(row.Disabled) > maxDisabledTools {
			return backendToolState{}, invalid
		}
		factory, known := backend.Lookup(row.Kind)
		slices.Sort(row.Disabled)
		for n, name := range row.Disabled {
			if !backendToolName.MatchString(name) || (n > 0 && row.Disabled[n-1] == name) || (known && !acceptsTool(factory, name)) {
				return backendToolState{}, invalid
			}
		}
		state.index[row.backendToolKey] = i
	}
	return state, nil
}

func (state backendToolState) disabled(key backendToolKey) []string {
	if i, ok := state.index[key]; ok {
		return state.Instances[i].Disabled
	}
	return []string{}
}

// Writer opens run off the actor. Each read owns its decoded slices; a
// subsequent edit cannot change a request already passed to a driver.
func (s *Server) disabledTools(id, kind string) ([]string, error) {
	factory, ok := backend.Lookup(kind)
	if !ok || !factory.CustomNames && len(factory.Tools) == 0 {
		return nil, nil
	}
	s.backendToolsMu.Lock()
	defer s.backendToolsMu.Unlock()
	state, err := s.readBackendTools()
	return state.disabled(backendToolKey{id, kind}), err
}

func (s *Server) backendToolChange(raw json.RawMessage) (proto.BackendSetToolDisabledParams, error) {
	var change proto.BackendSetToolDisabledParams
	var fields map[string]any
	bad := problem(proto.CodeBadRequest, "expected a configured instanceId, supported tool and boolean disabled")
	if configShape(json.NewDecoder(bytes.NewReader(raw)), 0) != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != 3 {
		return change, bad
	}
	change.InstanceID, _ = fields["instanceId"].(string)
	change.Tool, _ = fields["tool"].(string)
	var ok bool
	change.Disabled, ok = fields["disabled"].(bool)
	if !ok || !backendID.MatchString(change.InstanceID) || !backendToolName.MatchString(change.Tool) {
		return change, bad
	}
	instance, found := s.backends.Lookup(change.InstanceID)
	factory, known := backend.Lookup(instance.Kind)
	if !found || !known || !acceptsTool(factory, change.Tool) {
		return change, bad
	}
	return change, nil
}

func (s *Server) requestBackendTools(p *peer, f proto.Frame) {
	var change proto.BackendSetToolDisabledParams
	if f.Method == proto.MethodBackendSetToolDisabled {
		var err error
		change, err = s.backendToolChange(f.Params)
		if err != nil {
			p.reply(f.ID, nil, err)
			return
		}
	} else if _, ok := requestParams[struct{}](p, f); !ok {
		return
	}
	s.requestSettings(p, f.ID, f.Method, func() (any, error) {
		state, err := s.readBackendTools()
		if err != nil {
			return nil, err
		}
		if change.InstanceID != "" {
			if err := s.setToolDisabled(&state, change); err != nil {
				return nil, err
			}
		}
		result := proto.BackendTools{Instances: []proto.BackendToolSettings{}}
		for _, instance := range s.backends.Instances() {
			factory, ok := backend.Lookup(instance.Kind)
			if !ok || !factory.CustomNames && len(factory.Tools) == 0 {
				continue
			}
			result.Instances = append(result.Instances, proto.BackendToolSettings{
				InstanceID: instance.ID, Label: cmp.Or(instance.Label, instance.ID),
				Tools: nonNilJSONSlice(factory.Tools), CustomNames: factory.CustomNames,
				DisabledTools: state.disabled(backendToolKey{instance.ID, instance.Kind}),
			})
		}
		return result, nil
	})
}

// requestSettings holds backendToolsMu across the read, update and reply.
func (s *Server) setToolDisabled(state *backendToolState, change proto.BackendSetToolDisabledParams) error {
	instance, _ := s.backends.Lookup(change.InstanceID)
	key := backendToolKey{instance.ID, instance.Kind}
	names := state.disabled(key)
	n, found := slices.BinarySearch(names, change.Tool)
	if found == change.Disabled {
		return nil
	}
	if found {
		names = slices.Delete(names, n, n+1)
	} else {
		if len(names) >= maxDisabledTools {
			return problem(proto.CodeBadRequest, "too many disabled tools for instance")
		}
		names = slices.Insert(names, n, change.Tool)
	}
	if i, ok := state.index[key]; ok {
		state.Instances[i].Disabled = names
	} else {
		state.index[key] = len(state.Instances)
		state.Instances = append(state.Instances, savedBackendTools{key, names})
	}
	path := filepath.Join(s.cfg.StateDir, backendToolsFile)
	write := statefile.WriteOptions{Pattern: ".backend-tools-*.tmp", ExactMode: true, Sync: true}
	if s.cfg.StateDir == "" || s.ctx.Err() != nil || write.WriteJSON(path, backendToolsLimit, state) != nil {
		return problem(proto.CodeUnavailable, "cannot save backend-tools.json")
	}
	s.broadcast(proto.EventBackendToolsChanged, struct{}{})
	return nil
}
