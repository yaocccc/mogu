package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

type previewConfig struct{ pi.PreviewConfig }

func readPreviewConfig(agentDir, cwd string) previewConfig {
	return previewConfig{pi.ReadPreviewConfig(agentDir, cwd)}
}

func (c previewConfig) apply(st *session.State) { c.Apply(st) }

func enabledModels(agentDir, cwd string) []string { return pi.EnabledModels(agentDir, cwd) }

func configuredModels(models []view.ModelInfo, patterns []string) []view.ModelInfo {
	return pi.ConfiguredModels(models, patterns)
}

func (s *Server) modelsPreview(f proto.Frame) (any, error) {
	return s.previewForConnection(f, false)
}
func (s *Server) previewForConnection(f proto.Frame, routed bool) (any, error) {
	var v proto.ModelsPreviewParams
	if err := decode(f.Params, &v); err != nil {
		return nil, err
	}
	if s.index != nil {
		if _, _, ok := s.legacyInstance(); !ok {
			return nil, logicalUnavailable("not_legacy_pi")
		}
	}
	if v.File != "" {
		if routed && s.index != nil {
			row, m, e := s.fileMember(s.ctx, v.File, false)
			if e != nil {
				return nil, e
			}
			ms, e := s.index.Members(s.ctx, row.ID)
			if e != nil {
				return nil, e
			}
			if len(ms) != 1 || ms[0].Key != m.Key {
				return nil, logicalUnavailable("mixed_history")
			}
		} else if err := s.checkFileAccess(s.ctx, v.File); err != nil {
			return nil, err
		}
		file, err := s.sessionPath(v.File, false)
		if err != nil {
			return nil, err
		}
		st, c, err := pi.PreviewFile(s.cfg.AgentDir, file)
		if err != nil {
			return nil, err
		}
		return c.Result(&st), nil
	}
	cwd, err := s.gitDirectory(v.Cwd) // absolute or "~", existing; empty = default
	if err != nil {
		return nil, err
	}
	var st session.State
	c := readPreviewConfig(s.cfg.AgentDir, cwd)
	c.apply(&st)
	return c.Result(&st), nil
}
