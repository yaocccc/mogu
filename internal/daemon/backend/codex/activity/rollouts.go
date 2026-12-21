package activity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"strings"
	"syscall"

	"github.com/klauspost/compress/zstd"
	scan "github.com/yaocccc/mogu/internal/daemon/backend/activity"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

type Source struct {
	Home func(context.Context) (string, error)
}

// Signatures and fixed-length reads apply to the file on disk. Only decode
// after a receipt miss, and never commit a prefix of a damaged frame.
func (Source) Read(ctx context.Context, name string, r io.Reader, period session.ActivityRange) (session.ActivityFile, error) {
	zone, start, today := period.Zone, period.Start, period.Today
	if !strings.HasSuffix(name, ".zst") {
		return readCodexActivityFile(ctx, r, zone, start, today)
	}
	dec, err := zstd.NewReader(scan.Cancellable(ctx, r),
		zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(8<<20), zstd.WithDecoderMaxMemory(8<<20))
	if err != nil {
		return session.ActivityFile{}, err
	}
	defer dec.Close()
	// Bound total expansion too, independently of the window and line limits.
	limited := &io.LimitedReader{R: dec, N: (512 << 20) + 1}
	data, err := readCodexActivityFile(ctx, limited, zone, start, today)
	if ctx.Err() != nil {
		return session.ActivityFile{}, ctx.Err()
	}
	var ioErr *os.PathError
	if errors.As(err, &ioErr) {
		return session.ActivityFile{}, err
	}
	if err != nil || limited.N == 0 {
		// Treat invalid compressed data like an invalid JSONL file. A new
		// file signature triggers a replay once the rollout is repaired.
		return session.ActivityFile{FutureDay: math.MaxInt}, nil
	}
	return data, nil
}

// Only visit ordinary rollouts below the adapter's pinned sessions tree.
// Archive, logs, indexes and paths reported in thread metadata are not inputs.
func (s Source) Walk(ctx context.Context, visit func(string, *os.File, os.FileInfo) error) error {
	name, err := s.Home(ctx)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return err
	}
	defer root.Close()
	identity, err := root.Stat(".")
	if err != nil {
		return err
	}
	check := func() error {
		st, err := os.Lstat(name)
		if err != nil || !os.SameFile(identity, st) {
			return fmt.Errorf("Codex store changed during activity scan")
		}
		_, err = s.Home(ctx)
		return err
	}
	if err := check(); err != nil {
		return err
	}
	dir, err := root.Lstat("sessions")
	if errors.Is(err, fs.ErrNotExist) || err == nil && !dir.IsDir() {
		return nil
	}
	if err != nil {
		return err
	}
	sessions, err := root.OpenRoot("sessions")
	if err != nil {
		return err
	}
	defer sessions.Close()
	if st, err := sessions.Stat("."); err != nil || !os.SameFile(dir, st) {
		return fmt.Errorf("Codex sessions directory changed while opening")
	}
	err = fs.WalkDir(sessions.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		plain := strings.TrimSuffix(name, ".zst")
		if !d.Type().IsRegular() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(plain, ".jsonl") {
			return nil
		}
		if plain != name {
			// Codex can leave both versions during compression or resume.
			if st, err := sessions.Lstat(plain); err == nil {
				if st.Mode().IsRegular() {
					return nil
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		before, err := d.Info()
		if err != nil || !before.Mode().IsRegular() {
			return err
		}
		// A FIFO substituted after Info must not stall the shared scan.
		f, err := sessions.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !os.SameFile(before, opened) || !opened.Mode().IsRegular() {
			return fmt.Errorf("rollout changed while opening")
		}
		if err := visit(name, f, opened); err != nil {
			return err
		}
		if st, err := sessions.Lstat(name); err != nil || !os.SameFile(opened, st) {
			return fmt.Errorf("rollout changed during activity scan")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if st, err := root.Lstat("sessions"); err != nil || !os.SameFile(dir, st) {
		return fmt.Errorf("Codex sessions directory changed during activity scan")
	}
	return check()
}
