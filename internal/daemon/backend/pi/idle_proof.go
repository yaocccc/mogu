package pi

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

// An idle proof pins the selected file version and checks for a live
// binding on this driver. It does not exclude writers in other processes.
type idleProof struct {
	d         *Driver
	key       driver.NativeKey
	file      *os.File
	closeOnce sync.Once
	closeErr  error
	path, cwd string
	selected  os.FileInfo
}

func (d *Driver) AcquireIdle(ctx context.Context, k driver.NativeKey) (driver.IdleProof, error) {
	_, rel, err := d.locator(k)
	if err != nil || ctx.Err() != nil {
		return nil, driver.ErrHistory
	}
	path := filepath.Join(d.root, rel)
	f, st, err := d.openFile(rel)
	if err != nil {
		return nil, driver.ErrHistory
	}
	h, err := header(bufio.NewReader(f))
	if err != nil || !shared.SingleLink(st) || !d.matches(k, rel, h.ID, st) {
		f.Close()
		return nil, driver.ErrHistory
	}
	p := &idleProof{d: d, key: k, file: f, path: path, cwd: h.Cwd, selected: st}
	if err := p.Check(); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *idleProof) CWD() string           { return p.cwd }
func (p *idleProof) Selected() os.FileInfo { return p.selected }
func (p *idleProof) Close() error {
	p.closeOnce.Do(func() { p.closeErr = p.file.Close() })
	return p.closeErr
}
func (p *idleProof) Check() error {
	if _, ok := p.d.active.Load(p.key); ok {
		return driver.ErrBusy
	}
	if _, err := p.file.Stat(); err != nil {
		return driver.ErrHistory
	}
	st, err := os.Lstat(p.path)
	if err != nil || !shared.SingleLink(st) || !shared.SameFileVersion(p.selected, st) {
		return driver.ErrHistory
	}
	return nil
}

func (p *idleProof) BranchRun(after int64, limit int, verify func(int, string) bool) (driver.TurnOutcome, int64, []int64, error) {
	stop, stamp, users, err := session.RunEvidence(io.NewSectionReader(p.file, 0, p.selected.Size()), after, limit, verify)
	if err != nil {
		return "", 0, nil, driver.ErrHistory
	}
	return rpcAssistantOutcome(stop), stamp, users, nil
}

func (p *idleProof) BranchEvidence() (driver.TurnOutcome, int64, int64, error) {
	role, stop, stamp, user, err := session.TimedBranchEvidence(io.NewSectionReader(p.file, 0, p.selected.Size()))
	if err != nil {
		return "", 0, 0, driver.ErrHistory
	}
	if role == "assistant" {
		if out := rpcAssistantOutcome(stop); out != driver.NoTurnEvidence {
			return out, stamp, user, nil
		}
	}
	return driver.TurnInterrupted, stamp, user, nil
}
