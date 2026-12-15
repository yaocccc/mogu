// Package version defines the shared Mogu project version.
package version

import (
	"encoding/hex"
	"runtime/debug"
	"sync"
)

const Version = "0.1.1"

// Revision is empty for source archives and builds without VCS metadata.
// Do not run git on the user's host or expose other build settings.
var Revision = sync.OnceValue(func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return revision(info.Settings)
})

func revision(settings []debug.BuildSetting) string {
	var vcs, commit, suffix string
	for _, setting := range settings {
		switch setting.Key {
		case "vcs":
			vcs = setting.Value
		case "vcs.revision":
			commit = setting.Value
		case "vcs.modified":
			if setting.Value == "true" {
				suffix = "-dirty"
			}
		}
	}
	if vcs != "git" || (len(commit) != 40 && len(commit) != 64) {
		return ""
	}
	if _, err := hex.DecodeString(commit); err != nil {
		return ""
	}
	return commit[:12] + suffix
}

func Build() string {
	if rev := Revision(); rev != "" {
		return Version + " · " + rev
	}
	return Version
}
