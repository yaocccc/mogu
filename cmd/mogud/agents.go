package main

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
)

// GuideFile is the user-facing guide mogud places in the state directory.
const GuideFile = "AGENTS.md"

//go:embed assets/AGENTS.md
var guide []byte

// installGuide creates <dir>/AGENTS.md when it is missing. It never replaces
// or follows an existing entry, so user edits and symlinks are left alone.
func installGuide(dir string) error {
	path := filepath.Join(dir, GuideFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.Write(guide)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(path)
	}
	return err
}
