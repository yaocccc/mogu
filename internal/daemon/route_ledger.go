package daemon

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Durable write boundaries of a routed handoff. Production always uses the
// same catalog as discovery and reads. The subprocess test decorates these
// calls, not the SQLite transactions or their outcomes.
type routeLedger interface {
	AdvanceOperation(context.Context, string, string, string, string, string) (catalog.Operation, error)
	RegisterOperation(context.Context, catalog.Operation, []byte) (catalog.Operation, bool, error)
	BeginCreate(context.Context, catalog.Intent) (catalog.CreateDecision, error)
	CommitCreate(context.Context, string, string, driver.Metadata) (catalog.Logical, error)
	BeginTransfer(context.Context, catalog.TransferPlan) error
	CommitHandoff(context.Context, string, driver.NativeKey, string, string) error
	Checkpoint(context.Context, catalog.Segment, catalog.Boundary, uint64) error
}
