package session

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestR5TimedTailNearestUserOnActiveBranch(t *testing.T) {
	const branch = `{"type":"session","id":"session"}
{"type":"message","id":"first","message":{"role":"user","timestamp":10}}
{"type":"message","id":"other","parentId":"first","timestamp":30,"message":{"role":"user"}}
{"type":"message","id":"latest","parentId":"first","message":{"role":"user"}}
{"type":"message","id":"stop","parentId":"PARENT","timestamp":40,"message":{"role":"assistant","stopReason":"stop"}}
{"type":"session_info","id":"info","parentId":"stop"}`
	for parent, want := range map[string]int64{"first": 10, "latest": 0, "other": 30} {
		role, stop, terminal, user, err := TimedBranchEvidence(strings.NewReader(strings.Replace(branch, "PARENT", parent, 1)))
		require.That(t, err == nil && role == "assistant" && stop == "stop" && terminal == 40 && user == want, parent, role, stop, terminal, user, err)
	}
}
