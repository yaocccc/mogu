package daemon

import (
	"context"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
)

// DelegateProfile selects a model in a single configured backend instance.
type DelegateProfile struct {
	Backend     string `json:"backend"`
	Model       string `json:"model"`
	Thinking    string `json:"thinking,omitempty"`
	Description string `json:"description"`
}

func (p *DelegateProfile) UnmarshalJSON(data []byte) error {
	type profile DelegateProfile
	return decodeStrictJSON(data, (*profile)(p))
}

func (p DelegateProfile) valid(name string) bool {
	return backendID.MatchString(name) && backendID.MatchString(p.Backend) &&
		strings.TrimSpace(p.Model) != "" && strings.TrimSpace(p.Description) != ""
}

// Model discovery is cwd-dependent. Check on settings writes and again at dispatch.
func (s *Server) delegateRoute(ctx context.Context, cwd string, profile DelegateProfile) (proto.ModelRoute, error) {
	dir, err := s.catalogFor(ctx, catalogQuery{cwd: cwd, only: profile.Backend})
	if err != nil {
		return proto.ModelRoute{}, err
	}
	var id string
	for _, row := range dir.rows {
		if row.Model != profile.Model && (row.Provider == "" || row.Provider+"/"+row.Model != profile.Model) {
			continue
		}
		if id != "" {
			return proto.ModelRoute{}, logicalUnavailable("ambiguous_model")
		}
		id = row.RouteID
	}
	return findInRoutes(dir.rows, id, profile.Thinking)
}
