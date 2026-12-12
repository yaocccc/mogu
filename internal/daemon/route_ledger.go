package daemon

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
)

// Durable write boundaries for routed submissions. Production always uses the
// same catalog as discovery and reads. The subprocess test decorates these
// calls, not the SQLite transactions or their outcomes.
type routeLedger interface {
	AdvanceOperation(context.Context, string, string, string, string, string) (catalog.Operation, error)
	RegisterOperation(context.Context, catalog.Operation, []byte) (catalog.Operation, bool, error)
	Checkpoint(context.Context, catalog.Segment, catalog.Boundary, uint64) error
}
