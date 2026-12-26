package driver

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestValidImageData(t *testing.T) {
	t.Parallel()
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.StdEncoding.Strict()} {
		for _, n := range []int{0, 1, 3, 4091, 4092, 4095, 4096, 4097, 8192} {
			prefix := strings.Repeat("A", n)
			for _, tail := range []string{"", "YQ==", "YR==", "YQ==YQ==", "!!", "=\n", "\r\nAAA=", "AA\nAA\nAA\nAA", "\r\n" + strings.Repeat("YWFh", 4097)} {
				data := prefix + tail
				_, err := enc.DecodeString(data)
				require.Thatf(t, ValidImageData(data, enc) == (err == nil), "length %d, suffix %q", n, tail[:min(len(tail), 20)])
			}
		}
	}
}
