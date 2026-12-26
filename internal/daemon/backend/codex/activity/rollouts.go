package activity

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"strings"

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
	home, err := s.Home(ctx)
	if err != nil {
		return err
	}
	return scan.WalkSessionsDir(ctx, scan.SessionsWalkOptions{
		Dir:           home,
		DirLabel:      "Codex store",
		SessionsLabel: "Codex sessions directory",
		FileLabel:     func(string) string { return "rollout" },
		CheckDir: func() error {
			_, err := s.Home(ctx)
			return err
		},
		Filter: func(sessions *os.Root, name string, d fs.DirEntry) (bool, error) {
			plain := strings.TrimSuffix(name, ".zst")
			if !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(plain, ".jsonl") {
				return false, nil
			}
			if plain != name {
				// Codex can leave both versions during compression or resume.
				if st, err := sessions.Lstat(plain); err == nil {
					if st.Mode().IsRegular() {
						return false, nil
					}
				} else if !errors.Is(err, fs.ErrNotExist) {
					return false, err
				}
			}
			return true, nil
		},
		Visit: visit,
	})
}
