package daemon

import (
	"context"
	"os"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func samePiTail(a, b os.FileInfo) bool {
	return a != nil && b != nil && b.Mode().IsRegular() && singleNativeLink(b) && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

type piBranchProof interface {
	driver.IdleProof
	BranchEvidence() (driver.TurnOutcome, int64, int64, error)
	Selected() os.FileInfo
	CWD() string
}

// Caller owns reserveLogicalOpen. Resolve against the current open segment,
// not a file alias or the first-discovered member. Neither path starts a writer.
func (s *Server) reconcileOpen(ctx context.Context, id string, _ []catalog.Member, file string, selected os.FileInfo) {
	if file != "" {
		s.mu.Lock()
		owned := s.files[file] != nil
		s.mu.Unlock()
		if owned {
			return
		}
	}
	ev := s.inspectIdleTurns(ctx, id, selected)
	s.commitIdleTurns(ctx, ev)
}
