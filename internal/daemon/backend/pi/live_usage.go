package pi

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (r *runEvents) setToolUsageFactory(factory func() driver.ToolUsageObserver) {
	if factory == nil {
		return
	}
	r.live.working.NewExtensions = func() session.WorkingUsageObserver {
		observer := factory()
		if observer == nil {
			return nil
		}
		return namedToolUsage{observer}
	}
}

type namedToolUsage struct{ driver.ToolUsageObserver }

// WorkingState uses ApplyToolDetails for named observers. Its raw replay
// fallback is deliberately not part of the driver contract.
func (namedToolUsage) Apply(json.RawMessage, string) {}
