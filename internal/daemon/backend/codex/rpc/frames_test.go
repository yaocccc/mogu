package rpc

import (
	"bytes"
	"errors"
	"strconv"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/stdiorpc"
	"github.com/yaocccc/mogu/internal/require"
)

type pipeChunks struct{ *bytes.Reader }

func (r pipeChunks) Read(p []byte) (int, error) {
	return r.Reader.Read(p[:min(len(p), 8192)])
}

func TestFrameScannerBoundaries(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 4094, 4095, 4096, 8190, 8191, 8192, 8193, maxFrame - 1} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			const tail = "\n{}\r\nunfinished"
			data := bytes.Repeat([]byte{'x'}, n+len(tail))
			copy(data[n:], tail)
			s := stdiorpc.FrameScanner(pipeChunks{bytes.NewReader(data)}, maxFrame, false, ErrProtocol)
			require.Thatf(t, s.Scan() && bytes.Equal(s.Bytes(), data[:n]) && s.Scan() && s.Text() == "{}\r", "lost frame at size %d: %v", n, s.Err())
			require.Thatf(t, !s.Scan() && errors.Is(s.Err(), ErrProtocol), "unterminated frame accepted: %v", s.Err())
		})
	}
}
