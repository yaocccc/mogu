package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func footerQuotas() []PlanQuota {
	return []PlanQuota{{Label: "Codex", Short: "Cx", RemainingPercent: 24}, {Label: "Claude", Short: "Cl", RemainingPercent: 32}, {Label: "Fable", Short: "Fb", RemainingPercent: 43}}
}

// The rendered cells match the exported ranges at every width.
func TestSidebarFooterCellsMatchRendering(t *testing.T) {
	theme := testTheme()
	for _, quotas := range [][]PlanQuota{nil, footerQuotas()} {
		for inner := 0; inner <= 50; inner++ {
			ctx := SidebarContext{Usage: quotas, Connected: true}
			line := SidebarFooterLine(ctx, inner, theme)
			plain := ansi.Strip(line)
			if ansi.StringWidth(line) != inner {
				t.Fatalf("inner %d: width %d %q", inner, ansi.StringWidth(line), plain)
			}
			c := SidebarFooterGeometry(inner, quotas)
			cut := func(r FooterRange) string { return ansi.Cut(plain, r.Start, r.End) }
			if inner > 0 && cut(c.Daemon)[:len("●")] != "●" {
				t.Fatalf("inner %d daemon %q in %q", inner, cut(c.Daemon), plain)
			}
			if inner >= 3 && cut(c.Daemon) != "● ›" {
				t.Fatalf("inner %d daemon %q", inner, cut(c.Daemon))
			}
			require.Thatf(t, !strings.ContainsAny(plain, "☰⚙"), "inner %d shows a settings button: %q", inner, plain)
			require.Thatf(t, c.Usage.Empty() || (c.Usage.Start > c.Daemon.End && c.Usage.End == inner), "inner %d usage overlaps buttons: %+v", inner, c)
			// Usage never spills outside its own range.
			outside := ansi.Cut(plain, 0, c.Daemon.End)
			require.Thatf(t, !strings.Contains(outside, "%"), "inner %d usage outside its range: %q", inner, plain)
			require.Thatf(t, quotas != nil || !strings.Contains(plain, "%"), "usage without plans: %q", plain)
		}
	}
}

func TestSidebarFooterUsageForms(t *testing.T) {
	theme := testTheme()
	quotas := footerQuotas()
	for _, tc := range []struct {
		inner int
		want  string
	}{
		{40, "24% | 32% | 43%"}, // one form at every width
		{19, "24% | 32% | 43%"},
		{17, "24% | 32% | …"},
		{12, "24% | …"},
		{8, "24%"},
	} {
		plain := ansi.Strip(SidebarFooterLine(SidebarContext{Usage: quotas, Connected: true}, tc.inner, theme))
		if !strings.Contains(plain, tc.want) || !strings.HasSuffix(plain, tc.want) || !strings.HasPrefix(plain, "● ›") {
			t.Fatalf("inner %d: %q, want %q", tc.inner, plain, tc.want)
		}
	}
	// Narrow footers show whole shares or none: never a partial number.
	for inner := 4; inner < 8; inner++ {
		plain := ansi.Strip(SidebarFooterLine(SidebarContext{Usage: quotas}, inner, theme))
		require.Thatf(t, !strings.ContainsAny(strings.Replace(plain, "24%", "", 1), "0123456789"), "inner %d shows a cut badge: %q", inner, plain)
	}
}

// Compact shares keep the plugin's tone colors; separators are dim.
func TestSidebarFooterCompactColors(t *testing.T) {
	theme := testTheme()
	theme.Error, theme.Warning, theme.Dim = "#ff0000", "#ffaa00", "#555555"
	quotas := []PlanQuota{{Short: "Cx", RemainingPercent: 5, Tone: "danger"}, {Short: "Cl", RemainingPercent: 20, Tone: "warning"}, {Short: "Fb", RemainingPercent: 90}}
	line := SidebarFooterLine(SidebarContext{Usage: quotas, Connected: true}, 19, theme)
	if !strings.HasSuffix(ansi.Strip(line), "5% | 20% | 90%") {
		t.Fatalf("compact form %q", ansi.Strip(line))
	}
	for _, want := range []string{paint("5%", theme.Error), paint("20%", theme.Warning), paint("90%", theme.Text), paint(" | ", theme.Dim)} {
		require.Thatf(t, strings.Contains(line, want), "missing %q in %q", want, line)
	}
	theme.Dim = ""
	if line := PlanUsageLine(quotas, 14, theme); !strings.Contains(line, paint(" | ", theme.Muted)) {
		t.Fatalf("separator without Dim: %q", line)
	}
}

// A named daemon shows "● name ›"; the range covers the whole label, long and
// wide names are cut by cells, and plans keep room for compact shares.
func TestSidebarFooterDaemonName(t *testing.T) {
	theme := testTheme()
	for _, tc := range []struct {
		name   string
		quotas []PlanQuota
		inner  int
		want   string
	}{
		{"cc", nil, 27, "● cc ›"},
		{"cc", footerQuotas(), 27, "● cc ›"},
		{"一个很长很长很长的服务器名字", nil, 27, "● 一个很长很长很长的服务… ›"},
		{"一个很长很长很长的服务器名字", footerQuotas(), 27, "● 一个很… ›"},
		{"production-build-box", footerQuotas(), 27, "● produc… ›"},
		{"cc", footerQuotas(), 7, "● ›"}, // too narrow: the name is dropped
	} {
		ctx := SidebarContext{Usage: tc.quotas, Connected: true, DaemonName: tc.name}
		line := SidebarFooterLine(ctx, tc.inner, theme)
		plain := ansi.Strip(line)
		c := SidebarFooterGeometry(tc.inner, tc.quotas, tc.name)
		if ansi.StringWidth(line) != tc.inner || ansi.Cut(plain, c.Daemon.Start, c.Daemon.End) != tc.want {
			t.Fatalf("%q inner %d: %q daemon %+v, want %q", tc.name, tc.inner, plain, c.Daemon, tc.want)
		}
		require.Thatf(t, !strings.ContainsAny(plain, "☰⚙"), "%q: settings button shown: %q", tc.name, plain)
		if len(tc.quotas) > 0 && tc.inner >= 27 {
			if c.Usage.Empty() || c.Usage.Start <= c.Daemon.End || !strings.Contains(ansi.Cut(plain, c.Usage.Start, c.Usage.End), "24%") {
				t.Fatalf("%q: usage squeezed out: %q %+v", tc.name, plain, c)
			}
		}
	}
	// Control characters in a name never reach the terminal.
	line := SidebarFooterLine(SidebarContext{Connected: true, DaemonName: "a\x1b[2Jb"}, 27, theme)
	require.Thatf(t, !strings.Contains(line, "\x1b[2J"), "unsanitized name: %q", line)
	// Both sidebar sides place the label at the content start.
	for _, left := range []bool{true, false} {
		ctx := SidebarContext{OnLeft: left, Connected: true, DaemonName: "cc", Usage: footerQuotas()}
		rows := strings.Split(ansi.Strip(Sidebar(nil, theme, 30, 12, ctx)), "\n")
		start, _ := SidebarContentBounds(30, left)
		if got := ansi.Cut(rows[11], start, start+6); got != "● cc ›" {
			t.Fatalf("left=%v footer %q", left, rows[11])
		}
	}
}

func TestSidebarFooterConnectionColor(t *testing.T) {
	theme := testTheme()
	theme.Success, theme.Error = "#00ff00", "#ff0000"
	on := SidebarFooterLine(SidebarContext{Connected: true}, 20, theme)
	off := SidebarFooterLine(SidebarContext{}, 20, theme)
	require.Thatf(t, strings.Contains(on, paint("●", theme.Success)) && strings.Contains(off, paint("●", theme.Error)), "dot colors: %q / %q", on, off)
}

// The footer shows without plans, on both sides, and is the last row.
func TestSidebarFooterAlwaysPinned(t *testing.T) {
	theme := testTheme()
	for _, left := range []bool{true, false} {
		for _, height := range []int{4, 5, 12} {
			ctx := SidebarContext{OnLeft: left, Connected: true}
			layout := SidebarGeometry(height, ctx)
			rows := strings.Split(ansi.Strip(Sidebar(nil, theme, 24, height, ctx)), "\n")
			if height < 5 {
				require.Thatf(t, layout.UsageRow == -1, "height %d kept the footer", height)
				continue
			}
			if layout.UsageRow != height-1 || !strings.Contains(rows[height-1], "● ›") || strings.ContainsAny(rows[height-1], "☰⚙") {
				t.Fatalf("left=%v height %d footer %+v %q", left, height, layout, rows[height-1])
			}
			start, _ := SidebarContentBounds(24, left)
			if got := ansi.Cut(rows[height-1], start, start+3); got != "● ›" {
				t.Fatalf("left=%v daemon not at content start: %q", left, rows[height-1])
			}
		}
	}
}

// A footer with only hover details shows a neutral entry inside its own range
// and the frame lists the details after any meters, at every width.
func TestSidebarFooterDetailsOnly(t *testing.T) {
	theme := testTheme()
	for inner := 0; inner <= 40; inner++ {
		ctx := SidebarContext{UsageMore: true, Connected: true, DaemonName: "home"}
		line := SidebarFooterLine(ctx, inner, theme)
		plain := ansi.Strip(line)
		require.Thatf(t, ansi.StringWidth(line) == inner && !strings.Contains(plain, "%"), "inner %d: %q", inner, plain)
		c := SidebarFooterCellsFor(inner, ctx)
		if inner >= 5 {
			require.Thatf(t, !c.Usage.Empty() && strings.Contains(ansi.Cut(plain, c.Usage.Start, c.Usage.End), "…"), "inner %d: no entry %+v %q", inner, c, plain)
		}
		require.Thatf(t, c == SidebarFooterCellsFor(inner, ctx), "unstable geometry")
	}
	details := []PlanDetail{{Label: "Codex 5h", Value: "42%", Tone: "warning"}, {Label: "Codex credits", Value: "9.25"}}
	frame := PlanUsageFrame("Quota", footerQuotas()[:1], 32, theme, details...)
	text := ansi.Strip(strings.Join(frame, "\n"))
	require.Thatf(t, strings.Index(text, "Codex  ") < strings.Index(text, "Codex 5h") && strings.Contains(text, "Codex credits") && strings.Contains(strings.Join(frame, ""), paint("42%", theme.Warning)), "%s", text)
	for _, width := range []int{80, 32, 12, 5} {
		for _, row := range PlanUsageFrame("Quota", nil, width, theme, details...) {
			require.Thatf(t, ansi.StringWidth(row) == width, "width %d: %q", width, ansi.Strip(row))
		}
	}
	// Limited height: a fitting frame is unchanged; a taller one scrolls
	// under its title, clamped, at exact size; no room for a row is nil.
	fit, top := PlanUsageFrameIn("Quota", nil, 32, len(frame)+5, 9, theme, details...)
	require.That(t, top == 0 && strings.Join(fit, "\n") == strings.Join(PlanUsageFrame("Quota", nil, 32, theme, details...), "\n"), fit)
	cut, top := PlanUsageFrameIn("Quota", nil, 32, 5, 9, theme, details...)
	text = ansi.Strip(strings.Join(cut, "\n"))
	require.Thatf(t, len(cut) == 5 && top == 1 && strings.Contains(text, "Quota") && strings.Contains(text, "↕ 2-2/2") && strings.Contains(text, "credits") && !strings.Contains(text, "5h"), "%d %s", top, text)
	for _, row := range cut {
		require.Thatf(t, ansi.StringWidth(row) == 32, "%q", ansi.Strip(row))
	}
	none, _ := PlanUsageFrameIn("Quota", nil, 32, 4, 0, theme, details...)
	require.That(t, none == nil, none)
}
