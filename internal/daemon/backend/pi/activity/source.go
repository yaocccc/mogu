// Package activity reads the Pi history tree without acquiring a writer.
package activity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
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
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil {
			return err
		}
		if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			return fmt.Errorf("session file changed while opening: %s", path)
		}
		if err := visit(path, f, opened); err != nil {
			return err
		}
		return checkSessionFileIdentity(path, opened)
	})
}

// Reject path replacement, but allow the active writer to append.
func checkSessionFileIdentity(path string, opened os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(opened, current) {
		return fmt.Errorf("session file changed while reading: %s", path)
	}
	return nil
}
