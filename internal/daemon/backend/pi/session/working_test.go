package session

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

type nestedToolProbe struct{ name, id, details string }

func (*nestedToolProbe) Totals() (float64, float64) { return 0, 0 }
func (p *nestedToolProbe) ApplyToolDetails(name, id string, details json.RawMessage) {
	*p = nestedToolProbe{name, id, string(details)}
}

func TestNestedWorkingUsage(t *testing.T) {
	t.Parallel()
	const assistant = `"role":"assistant","content":[],"usage":{"input":90,"output":12}`
	const delta = `"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"child"}`
	for _, mode := range []string{"live", "replay"} {
		t.Run(mode, func(t *testing.T) {
			apply := func(events ...string) *WorkingState {
				w := WorkingState{NewExtensions: func() driver.ToolUsageObserver { return &nestedToolProbe{} }}
				var s State
				for _, raw := range events {
					if mode == "live" {
						s.ApplyRecord(ActorRecord{Raw: []byte(raw)}, &w, time.Time{})
					} else {
						w.Apply([]byte(raw), time.Time{})
					}
				}
				return &w
			}
			t.Run("tool-attribution", func(t *testing.T) {
				w := apply(`{"type":"agent_start"}`,
					`{"type":"tool_execution_start","parentToolCallId":"p","toolCallId":"c","toolName":"inspect"}`,
					`{"type":"message_end","message":{"role":"toolResult","parentToolCallId":"p","toolCallId":"c","details":{"count":1}}}`)
				if got := *w.Extensions.(*nestedToolProbe); got != (nestedToolProbe{"inspect", "c", `{"count":1}`}) {
					t.Fatalf("lost nested tool attribution: %+v", got)
				}
			})
			for name, raw := range map[string]string{
				"entry-end":     `{"type":"message_end","parentToolCallId":"p","message":{` + assistant + `}}`,
				"message-end":   `{"type":"message_end","message":{"parentToolCallId":"p",` + assistant + `}}`,
				"entry-delta":   `{"type":"message_update","parentToolCallId":"p",` + delta + `}`,
				"message-delta": `{"type":"message_update","message":{"parentToolCallId":"p",` + assistant + `},` + delta + `}`,
				"done":          `{"type":"message_update","assistantMessageEvent":{"type":"done","message":{"parentToolCallId":"p",` + assistant + `}}}`,
			} {
				t.Run(name, func(t *testing.T) {
					w := apply(`{"type":"agent_start"}`,
						`{"type":"message_end","message":{"role":"assistant","timestamp":1,"usage":{"input":40,"output":3}}}`, raw)
					if v := w.View(); v.Turn != 1 || v.Input != 40 || v.Output != 3 || w.Current || len(w.Finished) != 1 {
						t.Fatalf("child changed parent working state: %+v, finished=%d", v, len(w.Finished))
					}
				})
			}
		})
	}
}

type overflowingUsage struct{}

func (overflowingUsage) ApplyToolDetails(string, string, json.RawMessage) {}
func (overflowingUsage) Totals() (float64, float64)                       { return math.Inf(1), 1e308 }

func TestWorkingUsageOverflowStillEncodes(t *testing.T) {
	t.Parallel()
	w := WorkingState{Active: true, Extensions: overflowingUsage{}}
	w.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"assistant","usage":{"input":42,"output":1e308}}}`), time.Time{})
	v := w.View()
	if _, err := json.Marshal(v); err != nil || v.Input != 42 || v.Output != 0 {
		t.Fatalf("nonfinite extension or combined total escaped: %+v, %v", v, err)
	}
}
