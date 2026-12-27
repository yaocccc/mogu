package daemon

import (
	"context"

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

// Model discovery is cwd-dependent and runs only when a profile is used.
func (s *Server) delegateRoute(ctx context.Context, cwd string, profile DelegateProfile) (proto.ModelRoute, error) {
	dir, err := s.catalogFor(ctx, cwd, "", nil, profile.Backend)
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
