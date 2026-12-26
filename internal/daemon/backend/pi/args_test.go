package pi

import (
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestStartupArgs(t *testing.T) {
	t.Parallel()
	got, err := StartupArgs([]string{"--name=a=b", "--model", "test/model", "-ne"})
	require.NoError(t, err)
	require.That(t, slices.Equal(got, []string{"--name", "a=b", "--model", "test/model", "-ne"}), got)
	for _, args := range [][]string{{"--model"}, {"--api-key="}, {"--offline=secret"}, {"secret"}} {
		_, err := StartupArgs(args)
		require.That(t, err != nil && !strings.Contains(err.Error(), "secret"), "invalid startup args accepted or disclosed")
	}
}
