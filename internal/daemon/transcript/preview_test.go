package transcript

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestTranscriptPrefixBoundary(t *testing.T) {
	for limit, want := range []string{"…", "a…", "a…", "a…", "a界…", "a界…", "a界…", "a界…", "a界🙂"} {
		require.That(t, Prefix("a界🙂", limit) == want, limit)
	}
}
