package daemon

import (
	"crypto/sha256"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestDequeueOnlyMatchesQueueTailBeforeClear(t *testing.T) {
	ops := []catalog.Operation{
		{ID: "consumed", Intent: "followUp"},
		{ID: "withdrawn", Intent: "followUp"},
		{ID: "other-intent", Intent: "steer"},
		{ID: "after-clear", Intent: "followUp"},
	}
	same := sha256.Sum256([]byte("same"))
	queued := map[string][sha256.Size]byte{"consumed": same, "withdrawn": same, "other-intent": same}
	result := proto.DequeueResult{FollowUp: []string{"same", "not routed"}}
	taken, rest := dequeuedOps(ops, queued, result)
	if !slices.Equal(taken, ops[1:2]) || !slices.Equal(rest, []catalog.Operation{ops[0], ops[2], ops[3]}) {
		t.Fatalf("taken %v, remaining %v", taken, rest)
	}
}
