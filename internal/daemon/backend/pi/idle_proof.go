package pi

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// A short registry claim: never attached to a process. It excludes writers
// through aliases exactly as a file mutation does.
type idleProof struct {
	lease     *rpc.SessionLease
	file      *os.File
	closeOnce sync.Once
	closeErr  error
	path, cwd string
	selected  os.FileInfo
}

func (d *Driver) AcquireIdle(ctx context.Context, k driver.NativeKey) (driver.IdleProof, error) {
	rel, err := d.relative(k)
	if err != nil || ctx.Err() != nil {
		return nil, driver.ErrHistory
	}
	path := filepath.Join(d.root, rel)
	lease, err := rpc.AcquireSessionObservation(d.cfg.AgentDir, path)
	if err != nil {
		return nil, driver.ErrBusy
	}
	f, st, err := d.openFile(rel)
	if err != nil {
		lease.CloseObservation()
		return nil, driver.ErrHistory
	}
	h, err := header(bufio.NewReader(f))
	if err != nil || !singleLink(st) || !d.matches(k, rel, h.ID, st) || lease.CheckIdentity() != nil {
		f.Close()
		lease.CloseObservation()
		return nil, driver.ErrHistory
	}
	return &idleProof{lease: lease, file: f, path: path, cwd: h.Cwd, selected: st}, nil
}

func (p *idleProof) CWD() string           { return p.cwd }
func (p *idleProof) Selected() os.FileInfo { return p.selected }
func (p *idleProof) Close() error {
	p.closeOnce.Do(func() { p.closeErr = errors.Join(p.file.Close(), p.lease.CloseObservation()) })
	return p.closeErr
}
func (p *idleProof) Check() error {
	st, err := os.Lstat(p.path)
	if err != nil || !singleLink(st) || !os.SameFile(p.selected, st) || p.selected.Size() != st.Size() || !p.selected.ModTime().Equal(st.ModTime()) {
		return driver.ErrHistory
	}
	return p.lease.CheckIdentity()
}
func (p *idleProof) BranchTail() (driver.TurnOutcome, int64, error) {
	out, stamp, _, err := p.BranchEvidence()
	return out, stamp, err
}

func (p *idleProof) BranchEvidence() (driver.TurnOutcome, int64, int64, error) {
	role, stop, stamp, user, err := session.TimedBranchEvidence(io.NewSectionReader(p.file, 0, p.selected.Size()))
	if err != nil {
		return "", 0, 0, driver.ErrHistory
	}
	if role == "assistant" {
		switch stop {
		case "length", "stop":
			return driver.TurnCompleted, stamp, user, nil
		case "error", "aborted":
			return driver.TurnFailed, stamp, user, nil
		}
	}
	return driver.TurnInterrupted, stamp, user, nil
}
