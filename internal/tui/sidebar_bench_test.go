package tui

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

// Measure the projection used by rendering, focus restoration and hit testing.
// Mix published sessions, imports and ongoing first turns in a loaded page.
func BenchmarkSidebarChoices(b *testing.B) {
	for _, mode := range []string{"status", "project"} {
		b.Run(mode, func(b *testing.B) {
			m := &Model{}
			m.projects = []proto.Project{{Cwd: "/project"}}
			m.opts.SidebarByProject = mode == "project"
			m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].Key}
			for j := range 40 {
				id := itoa(j)
				h := proto.SessionSummary{LogicalID: id, Cwd: "/project", Title: "Session " + id, Modified: int64(50 - j)}
				if j%4 != 0 {
					h.LastUserAt = int64(j + 1)
				}
				m.recent = append(m.recent, h)
				if j%3 == 0 {
					m.running = append(m.running, proto.SessionInfo{LogicalID: id, Status: proto.StatusWorking, WorkingStartedAt: int64(j + 1)})
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				m.sideChoices()
			}
		})
	}
}

// A small live-only sidebar makes extra row copies visible even when
// preallocating a history page improves the mixed benchmark above.
func BenchmarkSidebarLiveRows(b *testing.B) {
	for _, n := range []int{5, 40} {
		for _, mode := range []string{"live", "sent", "mixed"} {
			b.Run(mode+itoa(n), func(b *testing.B) {
				m := &Model{}
				for j := range n {
					r := proto.SessionInfo{LogicalID: itoa(j), Status: proto.StatusWorking, WorkingStartedAt: int64(j + 1)}
					if mode == "sent" || mode == "mixed" && j%2 == 0 {
						r.LastUserAt = int64(j + 1)
					}
					m.running = append(m.running, r)
				}
				b.ReportAllocs()
				for b.Loop() {
					m.sideChoices()
				}
			})
		}
	}
}
