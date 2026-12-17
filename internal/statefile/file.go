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
// Sync flushes both the data and its publication under the final name.
type WriteOptions struct {
	Pattern   string
	ExactMode bool
	Sync      bool
}

var ErrTooLarge = errors.New("encoded JSON exceeds file size limit")

// WriteJSON checks the same byte limit as the reader, including indentation,
// escaped characters and the final newline, before creating a temporary file.
func (o WriteOptions) WriteJSON(path string, limit int, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if len(data) >= limit {
		return ErrTooLarge
	}
	return o.Write(path, append(data, '\n'))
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
	name := f.Name()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()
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
	if o.Sync {
		err = renameSynced(name, path)
	} else {
		err = os.Rename(name, path)
	}
	if err == nil {
		name = ""
	}
	return err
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
