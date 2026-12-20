package pi

import "github.com/yaocccc/mogu/internal/daemon/driver"

// Capabilities reports the same instance ceiling for either execution path.
func Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SetModel: true, SetThinking: true, Images: true, Steer: true,
		Fork: true, Compact: true, CompactInstructions: true, CompactInPlace: true,
		Commands: true, WorkerTranscript: true, LiveRename: true, Dequeue: true, FollowUp: true,

		RequireAppliedSelection: true, SharedSpeed: true,
	}
}
