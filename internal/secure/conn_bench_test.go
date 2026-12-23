package secure

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/require"
)

func BenchmarkConnRoundTrip(b *testing.B) {
	for _, size := range []int{256, 4 << 10, 64 << 10, 256 << 10} {
		b.Run(fmt.Sprintf("bytes=%d", size), func(b *testing.B) {
			ctx, c, s := connected(b, false, 1<<20)
			payload := bytes.Repeat([]byte("a"), size)
			writeErr := make(chan error, 1)
			b.SetBytes(int64(size))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				go func() { writeErr <- c.Write(ctx, websocket.MessageText, payload) }()
				_, got, err := s.Read(ctx)
				require.NoError(b, err)
				require.NoError(b, <-writeErr)
				require.That(b, len(got) == size, "short read")
			}
			b.StopTimer()
		})
	}
}
