package session

import (
	"errors"
	"os"
	"path/filepath"

	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

func regularSessionPath(path string) (os.FileInfo, error) {
	if !filepath.IsAbs(path) || filepath.Ext(path) != ".jsonl" {
		return nil, errors.New("select an absolute .jsonl session file")
	}
	return shared.RegularSessionPath(path)
}
