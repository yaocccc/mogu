package tui

import (
	"fmt"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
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

func BenchmarkSidebarMotionAndView(b *testing.B) {
	theme, _ := config.LoadTheme(config.DefaultThemeName)
	m := New(b.Context(), &client.Client{}, proto.DaemonInfo{
		Home: "/home/u",
		PluginSidebar: []view.PluginCard{
			{ID: "todo.tasks", Title: "Tasks", Text: "1. Review TUI\n2. Optimize sidebar\n3. Run tests"},
		},
	}, nil, Options{Cwd: "/home/u/project", Theme: theme, Keys: config.DefaultBindings()})
	m.width, m.height = 140, 40
	m.projectsKnown = true
	m.projects = []proto.Project{{Name: "project", Cwd: "/home/u/project"}}
	m.selected = proto.ProjectRef{Name: "project", Cwd: "/home/u/project"}
	m.recentPages.expanded = true
	now := time.Now().UnixMilli()
	for i := range 200 {
		s := proto.SessionSummary{LogicalID: fmt.Sprintf("row-%d", i), Name: fmt.Sprintf("Session %d", i), Cwd: "/home/u/project", Modified: now - int64(i)*60_000}
		if i%4 != 3 {
			s.ParentLogicalID = fmt.Sprintf("row-%d", i+1)
		}
		m.recent = append(m.recent, s)
		if i < 6 {
			m.running = append(m.running, proto.SessionInfo{LogicalID: s.LogicalID, Session: fmt.Sprintf("live-%d", i), Name: s.Name, Cwd: s.Cwd, Status: proto.StatusWorking, Modified: now})
		}
	}
	m.View()
	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		y := 2 + i%18
		i++
		m.Update(tea.MouseMotionMsg{X: 8, Y: y})
		_ = m.View()
	}
}

func BenchmarkDashboardTickAndView(b *testing.B) {
	theme, _ := config.LoadTheme(config.DefaultThemeName)
	m := New(b.Context(), &client.Client{}, proto.DaemonInfo{
		Home:          "/home/u",
		PluginWidgets: []proto.PluginWidget{{Kind: "card", ID: "todo.tasks", Title: "Tasks"}},
	}, nil, Options{Cwd: "/home/u/project", Theme: theme, Keys: config.DefaultBindings()})
	m.width, m.height = 140, 40
	m.dash.active = true
	cacheHit := 0.72
	var counts [view.ActivityDays]int
	for i := range counts {
		counts[i] = i % 7
	}
	m.dashboardData(view.Dashboard{
		Revision: 1,
		Window: &view.ActivityWindow{
			Start:      "2026-01-05",
			TodayIndex: 100,
			Counts:     counts,
			Stats: &view.DashboardStats{
				TodaySessions: 4, TodayTurns: 25, TodayProjects: 2, TodayTools: 30,
				Input: 12000, Output: 4000, CacheRead: 30000, TokenKnown: 7, CacheHit: &cacheHit,
				Models:   []view.ActivityCount{{Name: "model-a", Count: 18}, {Name: "model-b", Count: 7}},
				Projects: []view.ActivityCount{{Name: "/home/u/project", Count: 25}},
			},
		},
		PluginCards: []view.PluginCard{{ID: "todo.tasks", Title: "Tasks", Text: "item 1\nitem 2"}},
	})
	m.dashboardDoc(m.cur, 100, 32)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = m.dashboardPulsing()
		_ = m.dashboardDoc(m.cur, 100, 32)
	}
}
