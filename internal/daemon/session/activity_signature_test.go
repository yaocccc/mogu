package session

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func signatureFile(t testing.TB, data []byte) (*os.File, os.FileInfo) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "source")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, f.Close()) })
	_, err = f.Write(data)
	require.NoError(t, err)
	st, err := f.Stat()
	require.NoError(t, err)
	return f, st
}

func TestSourceSignature(t *testing.T) {
	const revision = "adapter-v2"
	for _, size := range []int{0, 1, 255, 256, 257, 511, 512, 4096} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			data := make([]byte, size)
			for i := range data {
				data[i] = byte(i % 251)
			}
			f, st := signatureFile(t, data)
			// Both samples count in full, even when they overlap or coincide.
			n := min(size, 256)
			input := revision + string(data[:n]) + string(data[size-n:])
			want := sourceVersion{int64(size), st.ModTime().UnixNano(), fmt.Sprintf("%x", sha256.Sum256([]byte(input)))}
			start, err := f.Seek(7, io.SeekStart)
			require.NoError(t, err)
			got, err := sourceSignature(f, st, revision)
			require.NoError(t, err)
			require.Thatf(t, got == want, "got %+v, want %+v", got, want)
			off, err := f.Seek(0, io.SeekCurrent)
			require.NoError(t, err)
			require.Thatf(t, off == start, "offset moved from %d to %d", start, off)
		})
	}
}

func BenchmarkSourceSignature(b *testing.B) {
	f, st := signatureFile(b, make([]byte, 4096))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := sourceSignature(f, st, "adapter-v2"); err != nil {
			b.Fatal(err)
		}
	}
}
