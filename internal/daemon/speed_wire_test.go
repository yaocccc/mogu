//go:build linux

package daemon_test

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A writer without native speed control must reject a tier before registration.
func TestPiNativeSpeedUnavailable(t *testing.T) {
	t.Parallel()
	for index, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			p := piScenarioFixture(t, "Model", index)
			routes := callResult[proto.ModelsResult](p.w, proto.MethodSessionModels, proto.SessionRef{Session: p.h}).Routes
			n := slices.IndexFunc(routes, func(r proto.ModelRoute) bool { return r.RouteID == p.pi })
			require.That(t, n >= 0 && routes[n].Available && len(routes[n].Speeds) == 0, routes)
			v := localInput(p.view.Meta, p.pi, "override", "never send")
			v.Speed = "fast"
			p.w.fails(proto.CodeBadRequest, proto.MethodSessionSubmit, v)
			p.w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: v.OperationID})

			s := p.turn("ordinary", "one turn")
			_, prompts := p.piCalls(t)
			require.That(t, s.Meta.Speed == "" && slices.Equal(prompts, []string{"one turn"}) &&
				len(p.journal("get_commands")) == 0, s.Meta.Speed, prompts)
		})
	}
}
