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
			m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].key}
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
