package render

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

// Only the latest tool run can have an activity card. Assistant prose, a new
// user message or a system boundary ends it; thinking alone does not.
func toolActivityGroup(visible []view.Item, opts Options) string {
	if !opts.ShowToolActivity {
		return ""
	}
	end := len(visible) - 1
	for end >= 0 {
		item := visible[end]
		if item.Role == "thinking" || (item.Role == "assistant" && strings.TrimSpace(item.Text) == "" && !item.Error) {
			end--
			continue
		}
		if !IsTool(item.Role) {
			return ""
		}
		start := end
		for start > 0 && IsTool(visible[start-1].Role) {
			start--
		}
		return "tool-group:" + visible[start].ID
	}
	return ""
}

func toolActivityDefaultExpanded(item view.Item) bool {
	if item.ToolSummary {
		return false // activity alone must never request details
	}
	if hasDisplayCard(item.Display) {
		return item.Display.Expanded
	}
	return changeTool(visualName(item.ToolName))
}

func changeTool(name string) bool {
	return name == "write" || name == "edit" || name == "filechange"
}

// Full groups and the three-call activity preview share child layout.
// Explicit folds always win, including in a live group.
func toolRun(items []view.Item, theme config.Theme, opts Options, width int, active, expanded bool) ([]string, []Block) {
	if !expanded && !active {
		return nil, nil
	}
	indent := min(2, max(0, width-1))
	prefix := strings.Repeat(" ", indent)
	var rows []string
	var blocks []Block
	if !expanded && len(items) > 3 {
		rows = append(rows, prefix+paint("…", theme.Muted))
		items = items[len(items)-3:]
	}
	for i, it := range items {
		child := opts
		child.loading.offset += len(rows)
		if !expanded {
			child.ExpandTools = toolActivityDefaultExpanded(it)
		} else if active && toolActivityDefaultExpanded(it) {
			// The child's default is local; explicit folds still win in isExpanded.
			child.ExpandTools = i >= len(items)-3
		}
		// Thaw only the visible tools. Folded groups never need their JSON.
		lines, children := toolLayout(it.MaterializeLayoutJSON(), theme, child, max(1, width-indent))
		blocks = appendBlocks(blocks, children, len(rows))
		for _, line := range lines {
			rows = append(rows, prefix+line)
		}
	}
	return rows, blocks
}

var loadingFrames = [...]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// HasToolAnimation is only a reason to tick while the session is busy.
func (doc *Document) HasToolAnimation() bool {
	return len(doc.ActivityRows)+len(doc.loadingRows) > 0
}

// AnimateToolRow paints one viewport line without changing the cached document.
func (doc *Document) AnimateToolRow(row int, line string, theme config.Theme, frame int) string {
	if slices.Contains(doc.ActivityRows, row) {
		return AnimateToolActivity(line, theme, frame)
	}
	if _, ok := slices.BinarySearch(doc.loadingRows, row); ok {
		// Only frame decoration and indentation precede the marker. Leave
		// identical glyphs in the label, hint and metadata untouched.
		return strings.Replace(line, loadingFrames[0], loadingFrames[frame%len(loadingFrames)], 1)
	}
	return line
}

var activityCallLabel = regexp.MustCompile(`[›⌄○] [0-9]+ calls`)

// AnimateToolActivity overlays a highlight on the original foreground colors.
// It never dims semantic colors or changes the cached, selectable document.
func AnimateToolActivity(row string, theme config.Theme, frame int) string {
	plain := ansi.Strip(row)
	location := activityCallLabel.FindStringIndex(plain)
	if location == nil {
		return row
	}
	start := ansi.StringWidth(plain[:location[0]]) + 2 // Keep the status marker in its original color.
	end := ansi.StringWidth(strings.TrimRight(plain, " │"))
	return animateForeground(row, theme, frame, start, end)
}

// AnimateWorkingLine brightens dim text, reversing the RECENTS sweep.
func AnimateWorkingLine(row string, frame int) string {
	return sweepText(ansi.Strip(row), frame, workbenchMuted, workbenchText)
}

func animateForeground(row string, theme config.Theme, frame, start, end int) string {
	sweep := highlightSweep(frame, end-start)
	palette, _ := frames.Palette(theme.FramePreset, "assistant")
	if palette[0] == palette[1] {
		return row
	}
	baseColor, _ := strconv.ParseUint(strings.TrimPrefix(theme.Text, "#"), 16, 24)
	if len(theme.Text) != 7 {
		baseColor = 0xc8c8cc
	}
	defaultRGB := [3]int{int(baseColor >> 16), int(baseColor >> 8 & 255), int(baseColor & 255)}
	rgb, restore := defaultRGB, "\x1b[39m"
	var out strings.Builder
	column := 0
	for seq, width := range sequences(row) {
		if width == 0 {
			// Track foreground changes while leaving all original ANSI attributes intact.
			if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
				params := strings.Split(seq[2:len(seq)-1], ";")
				for i := 0; i < len(params); i++ {
					code, _ := strconv.Atoi(params[i])
					switch {
					case code == 0 || code == 39:
						rgb, restore = defaultRGB, "\x1b[39m"
					case code == 38 && i+4 < len(params) && params[i+1] == "2":
						for c := range rgb {
							rgb[c], _ = strconv.Atoi(params[i+2+c])
						}
						restore = "\x1b[" + strings.Join(params[i:i+5], ";") + "m"
						i += 4
					case code == 38 && i+2 < len(params) && params[i+1] == "5":
						index, _ := strconv.Atoi(params[i+2])
						r, g, b, _ := ansi.IndexedColor(index).RGBA()
						rgb = [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
						restore = "\x1b[" + strings.Join(params[i:i+3], ";") + "m"
						i += 2
					case (code == 48 || code == 58) && i+4 < len(params) && params[i+1] == "2":
						i += 4
					case (code == 48 || code == 58) && i+2 < len(params) && params[i+1] == "5":
						i += 2
					case code >= 30 && code <= 37 || code >= 90 && code <= 97:
						index := Variant(code >= 90, code-90+8, code-30)
						r, g, b, _ := ansi.BasicColor(index).RGBA()
						rgb = [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
						restore = fmt.Sprintf("\x1b[%dm", code)
					}
				}
			}
			out.WriteString(seq)
			continue
		}
		if blend := sweep(column - start); column >= start && column < end && blend > 0 {
			var highlight [3]int
			for c := range highlight {
				// Tint toward a pale assistant accent, but never darken the base color.
				target := math.Max(float64(rgb[c]), float64(palette[1][c])*0.5+127.5)
				highlight[c] = int(math.Round(float64(rgb[c]) + (target-float64(rgb[c]))*blend))
			}
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm%s%s", highlight[0], highlight[1], highlight[2], seq, restore)
		} else {
			out.WriteString(seq)
		}
		column += width
	}
	return out.String()
}

// RECENTS, working messages and tool groups share 19 moving
// frames and 7 resting frames, but keep their own colors.
const sweepPeriod, sweepActive = 26, 19

func sweepCenter(frame, width int) (int, bool) {
	phase := frame % sweepPeriod
	return phase*(width+2)/(sweepActive-1) - 1, phase < sweepActive
}

func highlightSweep(frame, width int) func(int) float64 {
	center, active := sweepCenter(frame, width)
	return func(column int) float64 {
		if active {
			distance := float64(column-center) / 2.0
			if blend := math.Exp(-0.5*distance*distance) * 0.9; blend > 0.01 {
				return blend
			}
		}
		return 0
	}
}

// These foreground roles and thresholds mirror extensions/ui/folding.ts and
// tool-tokens.ts. Estimates describe saved payload size, never provider billing.
func tokenBadge(tokens int, theme config.Theme) string {
	if tokens <= 0 {
		return ""
	}
	count := fmt.Sprint(tokens)
	if tokens >= 1_000_000 {
		count = fmt.Sprintf("%.1fM", float64(tokens)/1_000_000)
	} else if tokens >= 1_000 {
		count = fmt.Sprintf("%.1fk", float64(tokens)/1_000)
	}
	color := visualDim(theme)
	if tokens >= 10_000 {
		color = theme.Error
	} else if tokens >= 5_000 {
		color = "#ffa500"
	}
	return paint("≈"+count+" tok", color)
}
func withToolBadge(content, badge string, width, minWidth int, right bool) string {
	available := width - ansi.StringWidth(badge) - 1
	if badge == "" || width < minWidth || available < 1 {
		return fit(content, width)
	}
	content = fit(content, available)
	padding := 1
	if right {
		padding = max(1, available+1-ansi.StringWidth(content))
	}
	return content + strings.Repeat(" ", padding) + badge
}

func toolCallMarker(item view.Item, expanded bool, theme config.Theme) string {
	arrow := Variant(expanded, "⌄", "›")
	symbol, color := "✓", theme.Success
	if !item.HasResult && item.Text == "" {
		symbol, color = "○", theme.Muted
	}
	if item.Running {
		symbol, color = "○", visualDim(theme)
	}
	if item.Error {
		symbol, color = "✗", theme.Error
	}
	return paint(arrow, theme.Muted) + " " + paint(symbol, color) + " "
}

func toolCallHeader(item view.Item, expanded bool, theme config.Theme, width int) string {
	minimal := minimalStyle(theme)
	// Every style shares the compact summary cap; full arguments stay in the
	// expanded body and the inspector.
	width = min(width, 80)
	name := cmp.Or(oneLine(item.ToolName), "tool")
	header := toolCallMarker(item, expanded, theme) + paint(name, theme.Text)
	if preview := toolPreview(item); preview != "" {
		// Keep the argument summary readable in the minimal styles.
		previewColor := Variant(minimal, theme.Muted, visualDim(theme))
		header += "  " + paint(oneLine(preview), previewColor)
	}
	// The badge follows the summary; a long summary is truncated first.
	return withToolBadge(header, tokenBadge(item.EstimatedTokens, theme), width, Variant(minimal, 24, 80), false)
}
func toolGroupHeader(items []view.Item, expanded bool, theme config.Theme, width int, active ...bool) string {
	arrow := Variant(expanded, "⌄", "›")
	counts := map[string]int{}
	var names []string
	failed, tokens := 0, 0
	for _, item := range items {
		name := cmp.Or(oneLine(item.ToolName), "tool")
		if counts[name] == 0 {
			names = append(names, name)
		}
		counts[name]++
		if item.Error {
			failed++
		}
		tokens += item.EstimatedTokens
	}
	minimal := minimalStyle(theme)
	format := Variant(minimal, "%d %s", "%d%s")
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf(format, counts[name], name))
	}
	arrowColor := theme.Muted
	if at(active, 0) {
		arrow, arrowColor = "○", visualDim(theme)
	}
	header := paint(arrow, arrowColor) + " "
	if minimal {
		// A quiet statistics row: secondary weight, still readable.
		header += paint(fmt.Sprintf("%d calls", len(items)), theme.Muted)
		header += "  " + paint(strings.Join(parts, " · "), theme.Muted)
	} else {
		header += paint(fmt.Sprintf("%d calls", len(items)), theme.Text)
		header += paint(" · ", theme.Muted) + paint(strings.Join(parts, "  "), visualDim(theme))
	}
	status := ""
	if failed > 0 {
		status = paint(fmt.Sprintf(" %d❌", failed), theme.Error)
	}
	badge := strings.Replace(tokenBadge(tokens, theme), " tok", "", 1)
	available := width
	if badge != "" && width >= 24 {
		available -= ansi.StringWidth(badge) + 1
	}
	if available > ansi.StringWidth(status) {
		header = fit(header, available-ansi.StringWidth(status)) + status
	} else {
		header = fit(header, available)
	}
	return withToolBadge(header, badge, width, 24, false)
}
