package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func rangeCaption(r *view.RangeSummary) string {
	if r == nil {
		return ""
	}
	var parts []string
	for _, v := range r.Ranges {
		s := strconv.FormatUint(v[0], 10)
		if v[1] != v[0] {
			s += "–" + strconv.FormatUint(v[1], 10)
		}
		parts = append(parts, s)
	}
	if r.More > 0 {
		parts = append(parts, fmt.Sprintf("…+%d", r.More))
	}
	return fmt.Sprintf("%d (#%s)", r.Records, strings.Join(parts, ", "))
}

func (m *Model) handoffCaption(h *view.HandoffSummary) string {
	if h == nil {
		return ""
	}
	if (h.Status != "complete" && h.Status != "excerpted") || (h.Target != "first" && h.Target != "reused") || h.Included == nil {
		return m.tr("Handoff awaiting verification", "交接待核验")
	}
	target := render.Variant(h.Target == "reused", m.tr("Target reused", "复用目标"), m.tr("First use of target", "首次使用目标"))
	parts := []string{target, m.tr("Included ", "已传递 ") + rangeCaption(h.Included)}
	if h.Status == "complete" {
		parts = append(parts, m.tr("No omissions in this handoff", "本次交接无省略"))
	} else {
		parts = append(parts, m.tr("Omitted ", "已省略 ")+rangeCaption(h.Omitted))
	}
	return strings.Join(parts, " · ")
}
