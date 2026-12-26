package activity

import (
	"bufio"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestReadLineLimitFormatting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		limit int
		want  string
	}{
		{500, "exceeds 500 bytes"},
		{1024, "exceeds 1 KiB"},
		{64 << 10, "exceeds 64 KiB"},
		{1 << 20, "exceeds 1 MiB"},
		{256 << 20, "exceeds 256 MiB"},
		{(1 << 20) + 512, "exceeds 1049088 bytes"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			require.That(t, formatByteLimit(tc.limit) == strings.TrimPrefix(tc.want, "exceeds "), formatByteLimit(tc.limit))
			if tc.limit <= 64<<10 {
				r := bufio.NewReader(strings.NewReader(strings.Repeat("x", tc.limit+1) + "\n"))
				got, err := ReadLine(r, nil, tc.limit, false)
				require.Thatf(t, got == nil && err != nil && strings.Contains(err.Error(), tc.want), "got=%v err=%v want=%q", got, err, tc.want)
			}
		})
	}
}

func TestReadLineSkipOversizedAndReleaseBuffer(t *testing.T) {
	t.Parallel()
	r := bufio.NewReader(strings.NewReader("123456\nok\n"))
	got, err := ReadLine(r, make([]byte, 0, (1<<20)+1), 4, true)
	require.That(t, err == nil && len(got) == 0, got, err)
	got, err = ReadLine(r, got[:0], 4, true)
	require.That(t, err == nil && string(got) == "ok" && cap(got) <= 1<<20, string(got), cap(got), err)
}
