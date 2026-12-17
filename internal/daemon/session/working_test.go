package session

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

type overflowingUsage struct{}

func (overflowingUsage) Apply(json.RawMessage, string) {}
func (overflowingUsage) Totals() (float64, float64)    { return math.Inf(1), 1e308 }

func TestWorkingUsageOverflowStillEncodes(t *testing.T) {
	w := WorkingState{Active: true, Extensions: overflowingUsage{}}
	w.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"assistant","usage":{"input":42,"output":1e308}}}`), time.Time{})
	v := w.View()
	if _, err := json.Marshal(v); err != nil || v.Input != 42 || v.Output != 0 {
		t.Fatalf("nonfinite extension or combined total escaped: %+v, %v", v, err)
	}
}
