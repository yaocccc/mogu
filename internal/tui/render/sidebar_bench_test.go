package render

import (
	"github.com/yaocccc/mogu/internal/view"
	"testing"
)

func BenchmarkSidebar(b *testing.B) {
	theme := zhTheme()
	ctx := SidebarContext{ProjectName: "mogu", ProjectCwd: "~/workspace/mogu", DaemonName: "local"}
	var tabs []SessionRow
	for range 12 {
		ctx.History = append(ctx.History, "优化 sidebar")
		tabs = append(tabs, SessionRow{ID: "1", Name: "检查布局"})
	}
	ctx.Todo = []view.PlanStep{{Goal: "检查布局", Status: "completed"}, {Goal: "运行测试", Status: "in_progress"}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx.TodoFrame = i
		Sidebar(tabs, theme, 32, 40, ctx)
	}
}
