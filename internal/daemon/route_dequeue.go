package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

// Pi returns text, not operation IDs. Only consider native queue admissions
// preceding this clear_queue write: later prompts can ACK before it does.
func (h *handle) piDequeueResult() func(json.RawMessage) (any, error) {
	queued := maps.Clone(h.routes.piQueued)
	return func(raw json.RawMessage) (any, error) {
		var result proto.DequeueResult
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, err
		}
		ops := h.routes.turns[""]
		if taken, remaining := dequeuedOps(ops, queued, result); len(taken) > 0 {
			h.settleRouteOps("", "dequeued", taken, remaining)
		}
		return result, nil
	}
}

// Each native queue is FIFO. Match from the tail so an identical message
// already consumed at the head is not marked as withdrawn.
func dequeuedOps(ops []catalog.Operation, queued map[string][sha256.Size]byte, result proto.DequeueResult) (taken, remaining []catalog.Operation) {
	if len(queued) == 0 || len(result.Steering)+len(result.FollowUp) == 0 {
		return nil, ops
	}
	counts := func(texts []string) map[[sha256.Size]byte]int {
		n := make(map[[sha256.Size]byte]int)
		for _, text := range texts {
			n[sha256.Sum256([]byte(text))]++
		}
		return n
	}
	queues := map[string]map[[sha256.Size]byte]int{
		proto.BehaviorSteer:    counts(result.Steering),
		proto.BehaviorFollowUp: counts(result.FollowUp),
	}
	for _, op := range slices.Backward(ops) {
		digest, ok := queued[op.ID]
		q := queues[op.Intent]
		if ok && q[digest] > 0 {
			taken = append(taken, op)
			q[digest]--
		} else {
			remaining = append(remaining, op)
		}
	}
	slices.Reverse(remaining)
	return taken, remaining
}
