// Package activity reads the Pi history tree without acquiring a writer.
package activity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	scan "github.com/yaocccc/mogu/internal/daemon/backend/activity"
)

type Source struct{ AgentDir string }

func (Source) ToolActivityKind() string { return "pi" }

func (s Source) Walk(ctx context.Context, visit func(string, *os.File, os.FileInfo) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	agentDir, err := filepath.Abs(s.AgentDir)
	if err != nil {
		return err
	}
	agentBefore, err := os.Lstat(agentDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !agentBefore.IsDir() {
		return fmt.Errorf("Pi agent directory is not a directory")
	}
	agentRoot, err := os.OpenRoot(agentDir)
	if err != nil {
		return err
	}
	defer agentRoot.Close()
	agentOpened, err := agentRoot.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(agentBefore, agentOpened) {
		return fmt.Errorf("Pi agent directory changed while opening")
	}
	checkAgent := func() error {
		st, err := os.Lstat(agentDir)
		if err != nil || !os.SameFile(agentOpened, st) {
			return fmt.Errorf("Pi agent directory changed during activity scan")
		}
		return nil
	}
	sessionsBefore, err := agentRoot.Lstat("sessions")
	if errors.Is(err, fs.ErrNotExist) || err == nil && !sessionsBefore.IsDir() {
		return checkAgent()
	}
	if err != nil {
		return err
	}
	sessionsRoot, err := agentRoot.OpenRoot("sessions")
	if err != nil {
		return err
	}
	defer sessionsRoot.Close()
	if st, err := sessionsRoot.Stat("."); err != nil || !os.SameFile(sessionsBefore, st) {
		return fmt.Errorf("Pi sessions directory changed while opening")
	}
	dir := filepath.Join(agentDir, "sessions")
	err = fs.WalkDir(sessionsRoot.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !d.Type().IsRegular() || filepath.Ext(name) != ".jsonl" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fullPath := filepath.Join(dir, filepath.FromSlash(name))
		return scan.VisitRegular(
			func() (*os.File, error) { return sessionsRoot.OpenFile(name, scan.OpenReadOnlyFlags, 0) },
			info,
			func() (os.FileInfo, error) { return sessionsRoot.Lstat(name) },
			"session file "+fullPath,
			func(f *os.File, opened os.FileInfo) error { return visit(fullPath, f, opened) },
		)
	})
	if err != nil {
		return err
	}
	if st, err := agentRoot.Lstat("sessions"); err != nil || !os.SameFile(sessionsBefore, st) {
		return fmt.Errorf("Pi sessions directory changed during activity scan")
	}
	return checkAgent()
}
