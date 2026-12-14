package render

import "testing"

func BenchmarkSidebar(b *testing.B) {
	theme := zhTheme()
	ctx := SidebarContext{ProjectName: "mogu", ProjectCwd: "~/workspace/mogu", DaemonName: "local"}
	var tabs []SessionRow
	for range 12 {
		ctx.History = append(ctx.History, "优化 sidebar")
		tabs = append(tabs, SessionRow{ID: "1", Name: "检查布局"})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx.Frame = i
		Sidebar(tabs, theme, 32, 40, ctx)
	}
}
