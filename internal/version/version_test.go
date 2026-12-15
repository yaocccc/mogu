package version

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestRevision(t *testing.T) {
	settings := []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: strings.Repeat("abcdef12", 5)}, {Key: "vcs.modified", Value: "true"}}
	if revision(nil) != "" || revision(settings) != "abcdef12abcd-dirty" || revision(settings[:2]) != "abcdef12abcd" {
		t.Fatal("expected short Git revision with an optional dirty marker")
	}
	settings[1].Value = strings.Repeat("X", 40)
	if revision(settings) != "" {
		t.Fatal("invalid revision exposed")
	}
}
