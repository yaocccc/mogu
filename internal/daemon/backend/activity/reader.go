// Package activity provides bounded, cancellable input for historical scans.
package activity

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

// Check cancellation between chunks of a record as well as between records.
type activityReader struct {
	ctx context.Context
	r   io.Reader
}

func (r activityReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func Cancellable(ctx context.Context, r io.Reader) io.Reader {
	return activityReader{ctx: ctx, r: r}
}

func NewReader(ctx context.Context, r io.Reader) *bufio.Reader {
	return bufio.NewReaderSize(Cancellable(ctx, r), 32*1024)
}

// MaxRecordBytes bounds a single cross-session activity scan record.
var MaxRecordBytes = 64 << 20

// ReadRecord consumes an oversized record through its newline and returns
// it empty. A single large message must not hide the rest of the history.
func ReadRecord(r *bufio.Reader, out []byte) ([]byte, error) {
	return ReadLine(r, out, MaxRecordBytes, true)
}

func formatByteLimit(limit int) string {
	switch {
	case limit >= 1<<20 && limit%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", limit>>20)
	case limit >= 1<<10 && limit%(1<<10) == 0:
		return fmt.Sprintf("%d KiB", limit>>10)
	default:
		return fmt.Sprintf("%d bytes", limit)
	}
}

// ReadLine reads one LF-delimited JSONL record, reusing out when bounded.
// When skipOversized is true, oversized records are drained and returned empty;
// otherwise an error is returned immediately.
func ReadLine(r *bufio.Reader, out []byte, limit int, skipOversized bool) ([]byte, error) {
	if cap(out) > 1<<20 {
		out = nil // Don't pin an exceptional buffer for the rest of the scan.
	}
	oversized := false
	for {
		part, err := r.ReadSlice('\n')
		if err == nil {
			part = part[:len(part)-1]
		}
		if oversized || len(out)+len(part) > limit {
			if !skipOversized {
				return nil, fmt.Errorf("session JSONL record exceeds %s", formatByteLimit(limit))
			}
			oversized, out = true, nil
		} else {
			out = append(out, part...)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return out, err
		}
	}
}

// VisitRegular opens a regular file verified against before, passes it to
// visit, and optionally re-checks its path identity after the read.
func VisitRegular(open func() (*os.File, error), before os.FileInfo, afterStat func() (os.FileInfo, error), label string, visit func(*os.File, os.FileInfo) error) error {
	if !before.Mode().IsRegular() {
		return nil
	}
	f, err := open()
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return fmt.Errorf("%s changed while opening", label)
	}
	if err := visit(f, opened); err != nil {
		return err
	}
	if afterStat != nil {
		current, err := afterStat()
		if err != nil {
			return err
		}
		if !current.Mode().IsRegular() || !os.SameFile(opened, current) {
			return fmt.Errorf("%s changed while reading", label)
		}
	}
	return nil
}
