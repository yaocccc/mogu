package version

import (
	"runtime/debug"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestRevision(t *testing.T) {
	settings := []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: strings.Repeat("abcdef12", 5)}, {Key: "vcs.modified", Value: "true"}}
	require.That(t, revision(nil) == "" && revision(settings) == "abcdef12abcd-dirty" && revision(settings[:2]) == "abcdef12abcd", "expected short Git revision with an optional dirty marker")
	settings[1].Value = strings.Repeat("X", 40)
	require.That(t, revision(settings) == "", "invalid revision exposed")
}
