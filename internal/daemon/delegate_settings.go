package daemon

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
)

// Immutable after publication. Writers can retain a snapshot for their lifetime.
type delegateProfiles map[string]DelegateProfile

func (s *Server) delegateSnapshot() delegateProfiles {
	if profiles := s.delegates.Load(); profiles != nil {
		return *profiles
	}
	return s.cfg.Delegates
}

func (profiles delegateProfiles) list() proto.DelegateList {
	out := proto.DelegateList{Profiles: make([]proto.DelegateProfile, 0, len(profiles))}
	for _, name := range slices.Sorted(maps.Keys(profiles)) {
		p := profiles[name]
		out.Profiles = append(out.Profiles, proto.DelegateProfile{
			Name: name, Backend: p.Backend, Model: p.Model, Thinking: p.Thinking, Description: p.Description,
		})
	}
	return out
}

func configuredProfile(p *proto.DelegateProfile) DelegateProfile {
	return DelegateProfile{Backend: p.Backend, Model: p.Model, Thinking: p.Thinking, Description: p.Description}
}

// requestSettings serializes these requests independently of session actors.
func (s *Server) delegateSettings(ctx context.Context, f proto.Frame) (any, error) {
	current := s.delegateSnapshot()
	if f.Method == proto.MethodDelegatesList {
		if len(f.Params) != 0 && decodeStrictJSON(f.Params, &struct{}{}) != nil {
			return nil, problem(proto.CodeBadRequest, "expected no parameters")
		}
		return current.list(), nil
	}
	var v proto.DelegatesUpdateParams
	if decodeStrictJSON(f.Params, &v) != nil || v.Before == nil && v.After == nil {
		return nil, problem(proto.CodeBadRequest, "expected before or after profile")
	}
	if s.cfg.StateDir == "" {
		return nil, problem(proto.CodeUnavailable, "delegate settings unavailable")
	}
	next := make(delegateProfiles, len(current)+1)
	maps.Copy(next, current)
	if b := v.Before; b != nil {
		p := configuredProfile(b)
		if !p.valid(b.Name) {
			return nil, problem(proto.CodeBadRequest, "invalid before profile")
		}
		if current[b.Name] != p {
			return nil, problem(proto.CodeConflict, "delegate profile changed")
		}
		delete(next, b.Name)
	}
	if a := v.After; a != nil {
		p := configuredProfile(a)
		if _, ok := s.backends.Lookup(p.Backend); !ok || !p.valid(a.Name) {
			return nil, problem(proto.CodeBadRequest, "expected a valid profile and enabled backend")
		}
		for name := range next {
			if strings.EqualFold(name, a.Name) {
				return nil, problem(proto.CodeConflict, "delegate name already in use")
			}
		}
		cwd, err := s.existingDirectory(v.Cwd)
		if err != nil {
			return nil, problem(proto.CodeBadRequest, "invalid working directory")
		}
		if _, err := s.delegateRoute(ctx, cwd, p); err != nil {
			return nil, logicalUnavailable(routeReason(err, "model_catalog_unavailable"))
		}
		next[a.Name] = p
	}

	// Discovery may be slow. Only compare and persist under the config lock;
	// manual edits must not become active as a side effect of an RPC.
	changed := !maps.Equal(current, next)
	err := withLockedConfig(s.cfg.StateDir, func(path string, data []byte, cfg FileConfig) error {
		if !maps.Equal(current, cfg.Delegates) {
			return problem(proto.CodeConflict, "delegate configuration changed; restart required")
		}
		if !changed {
			return nil
		}
		return writeConfigField(path, data, "delegates", next, func(check FileConfig) bool {
			return ctx.Err() == nil && maps.Equal(next, check.Delegates)
		})
	})
	if err != nil {
		if conflict, ok := err.(*proto.Error); ok {
			return nil, conflict
		}
		return nil, errors.New("could not save delegate settings in mogud.json")
	}
	if changed {
		s.delegates.Store(&next)
		s.broadcast(proto.EventDelegatesChanged, struct{}{})
	}
	return next.list(), nil
}
