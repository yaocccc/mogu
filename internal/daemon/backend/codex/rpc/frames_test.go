package rpc

import (
	"bytes"
	"errors"
	"strconv"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

type pipeChunks struct{ *bytes.Reader }

func (r pipeChunks) Read(p []byte) (int, error) {
	return r.Reader.Read(p[:min(len(p), 8192)])
}

func TestFrameScannerBoundaries(t *testing.T) {
	for _, n := range []int{1, 4094, 4095, 4096, 8190, 8191, 8192, 8193, maxFrame - 1} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			const tail = "\n{}\r\nunfinished"
			data := bytes.Repeat([]byte{'x'}, n+len(tail))
			copy(data[n:], tail)
			s := frameScanner(pipeChunks{bytes.NewReader(data)})
			require.Thatf(t, s.Scan() && bytes.Equal(s.Bytes(), data[:n]) && s.Scan() && s.Text() == "{}\r", "lost frame at size %d: %v", n, s.Err())
			require.Thatf(t, !s.Scan() && errors.Is(s.Err(), ErrProtocol), "unterminated frame accepted: %v", s.Err())
		})
	}
}

// One simulated pipe carries at least 64 KiB. For 128-byte frames this
// measures a burst of 512 lines, for larger frames one line per iteration.
func BenchmarkFrameScanner(b *testing.B) {
	for _, size := range []int{128, 1 << 20, maxFrame} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			frame := bytes.Repeat([]byte{'x'}, size)
			frame[size-1] = '\n'
			count := max(1, (64<<10)/size)
			input := bytes.Repeat(frame, count)
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			for b.Loop() {
				s := frameScanner(pipeChunks{bytes.NewReader(input)})
				n := 0
				for s.Scan() {
					n++
				}
				if n != count || s.Err() != nil {
					b.Fatalf("read %d frames: %v", n, s.Err())
				}
			}
		})
	}
}
