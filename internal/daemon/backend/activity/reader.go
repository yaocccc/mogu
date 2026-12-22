// Package activity provides bounded, cancellable input for historical scans.
package activity

import (
	"bufio"
	"context"
	"errors"
	"io"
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
	limit := MaxRecordBytes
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
			oversized, out = true, nil
		} else {
			out = append(out, part...)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return out, err
		}
	}
}
