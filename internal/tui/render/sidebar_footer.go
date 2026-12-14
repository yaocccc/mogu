package render

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// FooterRange is a half-open cell range [Start, End) relative to the first
// sidebar content cell (SidebarContentBounds). An empty range has End <= Start.
type FooterRange struct{ Start, End int }

func (r FooterRange) Empty() bool { return r.End <= r.Start }

// Contains reports whether content cell x lies in the range.
func (r FooterRange) Contains(x int) bool { return x >= r.Start && x < r.End }

// SidebarFooterCells locates the pinned footer's targets: the daemon selector
// on the left and plan usage right-aligned after it. Both rendering and hit
// tests use it.
type SidebarFooterCells struct {
	Daemon, Usage FooterRange
}

const (
	footerDaemonDot   = "●"
	footerDaemonArrow = "›"
)

// SidebarFooterGeometry lays out a footer of inner content cells. The
// optional name is the daemon's display name ("● name ›"); with plans the
// name is truncated so the usage slot keeps room for its compact percentages.
func SidebarFooterGeometry(inner int, quotas []PlanQuota, name ...string) SidebarFooterCells {
	c, _ := footerLayout(inner, quotas, false, name...)
	return c
}

// SidebarFooterCellsFor is SidebarFooterGeometry for a full context, including
// a hover-only detail entry.
func SidebarFooterCellsFor(inner int, ctx SidebarContext) SidebarFooterCells {
	c, _ := footerLayout(inner, ctx.Usage, ctx.UsageMore, ctx.DaemonName)
	return c
}

// footerMore is the neutral entry of a footer that has only hover details.
const footerMore = "…"

// footerLayout also returns the daemon name as fitted into its range.
func footerLayout(inner int, quotas []PlanQuota, more bool, names ...string) (SidebarFooterCells, string) {
	var c SidebarFooterCells
	usage := len(quotas) > 0 || more
	switch {
	case inner >= 3: // "● ›" or "● name ›", then plan usage
		name := oneLine(at(names, 0))
		room := inner - 3 // cells beyond "● ›"
		if len(quotas) > 0 {
			room -= 1 + min(planUsageMinWidth(quotas), max(0, room-1)/2*2)
		} else if more {
			room -= 1 + min(ansi.StringWidth(footerMore), max(0, room-1))
		}
		if name != "" && room >= 2 { // " " plus at least one cell of name
			name = ansi.Truncate(name, room-1, "…")
		} else {
			name = ""
		}
		w := 3
		if name != "" {
			w += 1 + ansi.StringWidth(name)
		}
		c.Daemon = FooterRange{0, w}
		if usage && inner-(w+1) > 0 {
			c.Usage = FooterRange{w + 1, inner}
		}
		return c, name
	case inner >= 1:
		c.Daemon = FooterRange{0, 1}
	}
	return c, ""
}

// SidebarFooterLine renders the footer at exactly the cells reported by
// SidebarFooterGeometry(inner, ctx.Usage, ctx.DaemonName). The daemon dot is
// green while connected and uses the error color otherwise.
func SidebarFooterLine(ctx SidebarContext, inner int, t config.Theme) string {
	c, name := footerLayout(inner, ctx.Usage, ctx.UsageMore, ctx.DaemonName)
	if inner <= 0 {
		return ""
	}
	cells := make([]string, 0, 4)
	at := 0
	place := func(r FooterRange, s string) {
		if r.Empty() {
			return
		}
		cells = append(cells, strings.Repeat(" ", r.Start-at), s)
		at = r.Start + ansi.StringWidth(ansi.Strip(s))
	}
	dot := Variant(ctx.Connected, t.Success, t.Error)
	daemon := paint(footerDaemonDot, dot)
	if c.Daemon.End-c.Daemon.Start >= 3 {
		if name != "" {
			daemon += " " + paint(name, t.Text)
		}
		daemon += " " + paint(footerDaemonArrow, t.Muted)
	}
	place(c.Daemon, daemon)
	if !c.Usage.Empty() {
		s := PlanUsageLine(ctx.Usage, c.Usage.End-c.Usage.Start, t)
		if len(ctx.Usage) == 0 {
			s = paint(footerMore, t.Muted)
		}
		if s != "" {
			w := ansi.StringWidth(s)
			place(FooterRange{c.Usage.End - w, c.Usage.End}, s)
		}
	}
	cells = append(cells, strings.Repeat(" ", max(0, inner-at)))
	return strings.Join(cells, "")
}
