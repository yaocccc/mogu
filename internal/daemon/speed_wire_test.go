//go:build linux

package daemon_test

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A Pi writer has no native speed control. Neither a failed preference
// change nor a rejected override may become an input to the agent.
func TestPiNativeSpeedUnavailable(t *testing.T) {
	for index, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			p := piScenarioFixture(t, "Model", index)
			states := callResult[[]proto.SpeedState](p.w, proto.MethodSpeedList, nil)
			require.That(t, len(states) == 0, states)
			err := p.call(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: p.owner.ID, Level: "fast"}, nil)
			require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "unsupported_speed", err)

			routes := callResult[proto.ModelsResult](p.w, proto.MethodSessionModels, proto.SessionRef{Session: p.h}).Routes
			n := slices.IndexFunc(routes, func(r proto.ModelRoute) bool { return r.RouteID == p.pi })
			require.That(t, n >= 0 && routes[n].Available && !routes[n].SharedSpeed && len(routes[n].Speeds) == 0, routes)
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
