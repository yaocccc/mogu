package session_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/activity"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

func piSource(root string) shared.ActivitySource { return activity.Source{AgentDir: root} }

// Exercise listing, history and activity against the same oversized records.
// Not parallel: oversizedRecordFixture temporarily lowers package-global scan limits.
func TestScansIsolateOversizedRecordToItsFile(t *testing.T) {
	session.CheckScansIsolateOversizedRecordToItsFile(t, piSource)
}

func TestScansSkipFileWithOversizedHeader(t *testing.T) {
	session.CheckScansSkipFileWithOversizedHeader(t, piSource)
}
