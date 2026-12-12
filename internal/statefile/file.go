// Package statefile handles bounded reads and atomic file replacement.
// Callers choose and validate the parent directory and hold any required lock.
package statefile

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// WriteOptions describes a temporary file in the destination directory.
// CreateTemp starts at 0600 before umask. ExactMode sets 0600 explicitly.
type WriteOptions struct {
	Pattern   string
	ExactMode bool
	Sync      bool
}

func (o WriteOptions) Write(path string, data []byte) error {
	return o.replace(context.Background(), path, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	})
}

// Encode writes one JSON value and its terminating newline. A cancelled
// refresh must not overwrite the cache with a superseded result.
func Encode(ctx context.Context, path, pattern string, value any) error {
	return WriteOptions{Pattern: pattern}.replace(ctx, path, func(f *os.File) error { return json.NewEncoder(f).Encode(value) })
}

func (o WriteOptions) replace(ctx context.Context, path string, write func(*os.File) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), o.Pattern)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if o.ExactMode {
		err = f.Chmod(0600)
	}
	if err == nil {
		err = write(f)
	}
	if err == nil && o.Sync {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// ReadJSON reads a regular file with a bounded size. The opened file must
// match the one checked by Lstat. Never include JSON input in an error.
func ReadJSON(path string, limit int64, accept func(os.FileMode) bool, dst any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	invalid := errors.New("invalid state file")
	if !info.Mode().IsRegular() || info.Size() > limit || accept != nil && !accept(info.Mode()) {
		return invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return invalid
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(info, st) {
		return invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit || json.Unmarshal(data, dst) != nil {
		return invalid
	}
	return nil
}
