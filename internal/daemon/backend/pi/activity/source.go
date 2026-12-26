// Package activity reads the Pi history tree without acquiring a writer.
package activity

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	scan "github.com/yaocccc/mogu/internal/daemon/backend/activity"
)

type Source struct{ AgentDir string }

func (Source) ToolActivityKind() string { return "pi" }

func (s Source) Walk(ctx context.Context, visit func(string, *os.File, os.FileInfo) error) error {
	agentDir, err := filepath.Abs(s.AgentDir)
	if err != nil {
		return err
	}
	dir := filepath.Join(agentDir, "sessions")
	return scan.WalkSessionsDir(ctx, scan.SessionsWalkOptions{
		Dir:           agentDir,
		MissingDirOK:  true,
		DirLabel:      "Pi agent directory",
		SessionsLabel: "Pi sessions directory",
		FileLabel:     func(name string) string { return "session file " + filepath.Join(dir, filepath.FromSlash(name)) },
		Filter: func(_ *os.Root, name string, _ fs.DirEntry) (bool, error) {
			return filepath.Ext(name) == ".jsonl", nil
		},
		Visit: func(name string, f *os.File, opened os.FileInfo) error {
			return visit(filepath.Join(dir, filepath.FromSlash(name)), f, opened)
		},
	})
}
