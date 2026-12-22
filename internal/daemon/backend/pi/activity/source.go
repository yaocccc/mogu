// Package activity reads the Pi history tree without acquiring a writer.
package activity

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	scan "github.com/yaocccc/mogu/internal/daemon/backend/activity"
)

type Source struct{ AgentDir string }

func (Source) ToolActivityKind() string { return "pi" }

func (s Source) Walk(ctx context.Context, visit func(string, *os.File, os.FileInfo) error) error {
	dir, err := filepath.Abs(filepath.Join(s.AgentDir, "sessions"))
	if err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if path == dir && errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 || filepath.Ext(path) != ".jsonl" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return scan.VisitRegular(
			func() (*os.File, error) { return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) },
			info,
			func() (os.FileInfo, error) { return os.Lstat(path) },
			"session file "+path,
			func(f *os.File, opened os.FileInfo) error { return visit(path, f, opened) },
		)
	})
}
