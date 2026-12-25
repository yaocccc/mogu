package daemon

import (
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/view"
)

// quotaDisplay receives the enabled plans in display order. Instance labels
// depend on all visible plans, even those beyond both popover limits.
func quotaDisplay(plans []view.PlanQuota) (*view.PluginFooter, *view.PluginMeterCard) {
	var first *view.PlanQuota
	multiple := false
	for i := range plans {
		p := &plans[i]
		if !quotaVisible(*p) {
			continue
		}
		if first == nil {
			first = p
		} else if first.InstanceID != p.InstanceID {
			multiple = true
			break
		}
	}
	if first == nil {
		return nil, nil
	}

	footer := &view.PluginFooter{Title: "QUOTA"}
	footer.Meters, footer.Details = quotaRows(plans, multiple, 8)
	if len(footer.Meters) == 0 {
		return footer, nil
	}
	card := &view.PluginMeterCard{ID: "quota", Title: "QUOTA", Popover: "hover"}
	card.Meters, card.Details = quotaRows(plans, multiple, 64)
	return footer, card
}

func quotaText(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func quotaVisible(p view.PlanQuota) bool {
	if p.Label == "" || !quotaText(p.Label, 128) || !quotaText(p.InstanceID, 128) {
		return false
	}
	if p.RemainingPercent != nil {
		return *p.RemainingPercent >= 0 && *p.RemainingPercent <= 100
	}
	// A decimal balance must be finite and fit the 64-byte detail value.
	return p.UnlimitedCredits || p.Credits != nil && *p.Credits >= 0 && *p.Credits < 1e64
}

func quotaRows(plans []view.PlanQuota, multiple bool, meterLimit int) ([]view.PluginMeter, []view.PluginFooterDetail) {
	meters := []view.PluginMeter{}
	var details []view.PluginFooterDetail
	for _, p := range plans {
		if len(meters) == meterLimit && len(details) == 64 {
			break
		}
		if !quotaVisible(p) {
			continue
		}
		// The popover already shows this surface's meters. Excess weeks
		// join the other details in plan order.
		meter := p.RemainingPercent != nil && p.WindowMinutes == 10080 && len(meters) < meterLimit
		if !meter && len(details) == 64 {
			continue
		}
		label := p.Label
		if multiple && p.InstanceID != "" {
			label = p.InstanceID + " · " + label
			if len(label) > 128 {
				label = p.InstanceID
			}
		}
		reset := p.ResetAt
		if reset < 0 || reset > 1<<53-1 {
			reset = 0
		}
		tone := ""
		if left := p.RemainingPercent; left != nil {
			switch {
			case *left <= 10:
				tone = "danger"
			case *left <= 25:
				tone = "warning"
			}
		}
		if meter {
			if !quotaText(p.Short, 16) {
				p.Short = ""
			}
			if !validLogoRef(p.Logo) {
				p.Logo = ""
			}
			meters = append(meters, view.PluginMeter{Label: label, Short: p.Short, Logo: p.Logo, Percent: *p.RemainingPercent, Tone: tone, ResetAt: reset})
			continue
		}

		d := view.PluginFooterDetail{Label: label, Tone: tone, ResetAt: reset}
		switch {
		case p.RemainingPercent != nil:
			d.Value = quotaNumber(*p.RemainingPercent) + "%"
			if tone != "" {
				d.Spans = []view.PluginSpan{{Text: d.Value, Bold: true, Tone: tone}}
			}
		case p.UnlimitedCredits:
			d.Value = "∞"
		default:
			d.Value = quotaNumber(*p.Credits)
		}
		details = append(details, d)
	}
	return meters, details
}

func quotaNumber(value float64) string {
	return strconv.FormatFloat(math.Floor(value+0.5), 'f', 0, 64)
}
