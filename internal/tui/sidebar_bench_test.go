package tui

import (
	"fmt"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func BenchmarkSideEntries(b *testing.B) {
	for _, n := range []int{20, 200, 1000} {
		for _, kind := range []string{"flat", "threaded", "live"} {
			b.Run(fmt.Sprintf("%s/%d", kind, n), func(b *testing.B) {
				var m Model
				for i := range n {
					s := proto.SessionSummary{LogicalID: fmt.Sprintf("row-%d", i), Name: "Session", Modified: int64(n - i)}
					if kind == "threaded" && i%4 != 3 {
						s.ParentLogicalID = fmt.Sprintf("row-%d", i+1)
					}
					m.recent = append(m.recent, s)
					if kind == "live" && i < 8 {
						m.running = append(m.running, proto.SessionInfo{LogicalID: s.LogicalID, Session: fmt.Sprintf("live-%d", i), Name: "Live"})
					}
				}
				for b.Loop() {
					m.sideEntries()
				}
			})
		}
	}
}
