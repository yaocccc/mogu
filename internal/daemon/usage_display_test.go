package daemon

import (
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/view"
)

func TestQuotaDisplayWeekly(t *testing.T) {
	t.Parallel()
	plans := []view.PlanQuota{
		{InstanceID: "work", Label: "Codex", Short: "Cx", WindowMinutes: 10080, RemainingPercent: new(25.1), ResetAt: 4000000000000},
		{InstanceID: "other", Label: "Unknown", WindowMinutes: 10080},
		{InstanceID: "work", Label: "Claude", Short: "Cl", WindowMinutes: 10080, RemainingPercent: new(25.0)},
		{InstanceID: "work", Label: "Model", WindowMinutes: 10080, RemainingPercent: new(10.0)},
		{InstanceID: "work", Label: "Empty", WindowMinutes: 10080, RemainingPercent: new(0.0)},
	}
	meters := []view.PluginMeter{
		{Label: "Codex", Short: "Cx", Percent: 25.1, ResetAt: 4000000000000},
		{Label: "Claude", Short: "Cl", Percent: 25, Tone: "warning"},
		{Label: "Model", Percent: 10, Tone: "danger"},
		{Label: "Empty", Percent: 0, Tone: "danger"},
	}
	footer, card := quotaDisplay(plans)
	if !reflect.DeepEqual(footer, &view.PluginFooter{Title: "QUOTA", Meters: meters}) ||
		!reflect.DeepEqual(card, &view.PluginMeterCard{ID: "quota", Title: "QUOTA", Popover: "hover", Meters: meters}) {
		t.Fatalf("weekly meters: footer=%+v card=%+v", footer, card)
	}
}

func TestQuotaDisplayDetails(t *testing.T) {
	t.Parallel()
	longID := strings.Repeat("x", 128)
	plans := []view.PlanQuota{
		{InstanceID: "work", Label: "Codex 5h", WindowMinutes: 300, RemainingPercent: new(9.8), ResetAt: 5000},
		{InstanceID: "work", Label: "Codex 7d", WindowMinutes: 10080, RemainingPercent: new(70.0)},
		{InstanceID: "work", Label: "Codex credits", Credits: new(0.0)},
		{InstanceID: "other", Label: "Unknown duration", RemainingPercent: new(10.1)},
		{InstanceID: "other", Label: "Daily", WindowMinutes: 1440, RemainingPercent: new(50.5)},
		{InstanceID: "other", Label: "Other credits", UnlimitedCredits: true},
		{InstanceID: longID, Label: "Weekly", WindowMinutes: 10080, RemainingPercent: new(100.0)},
	}
	meters := []view.PluginMeter{{Label: "work · Codex 7d", Percent: 70}, {Label: longID, Percent: 100}}
	details := []view.PluginFooterDetail{
		{Label: "work · Codex 5h", Value: "10%", Tone: "danger", ResetAt: 5000, Spans: []view.PluginSpan{{Text: "10%", Bold: true, Tone: "danger"}}},
		{Label: "work · Codex credits", Value: "0"},
		{Label: "other · Unknown duration", Value: "10%", Tone: "warning", Spans: []view.PluginSpan{{Text: "10%", Bold: true, Tone: "warning"}}},
		{Label: "other · Daily", Value: "51%"},
		{Label: "other · Other credits", Value: "∞"},
	}
	footer, card := quotaDisplay(plans)
	if !reflect.DeepEqual(footer, &view.PluginFooter{Title: "QUOTA", Meters: meters, Details: details}) ||
		!reflect.DeepEqual(card, &view.PluginMeterCard{ID: "quota", Title: "QUOTA", Popover: "hover", Meters: meters, Details: details}) {
		t.Fatalf("mixed plans: footer=%+v card=%+v", footer, card)
	}
	if plans[0].Label != "Codex 5h" || *plans[0].RemainingPercent != 9.8 || plans[6].Label != "Weekly" {
		t.Fatalf("display changed original plans: %+v", plans)
	}
}

func TestQuotaDisplayOnlyCredits(t *testing.T) {
	t.Parallel()
	footer, card := quotaDisplay([]view.PlanQuota{
		{InstanceID: "work", Label: "Balance", Credits: new(1.25)},
		{InstanceID: "work", Label: "Extra", Credits: new(1.75), ResetAt: 1234},
		{InstanceID: "missing", Label: "Missing credits"},
	})
	want := &view.PluginFooter{Title: "QUOTA", Meters: []view.PluginMeter{}, Details: []view.PluginFooterDetail{
		{Label: "Balance", Value: "1"}, {Label: "Extra", Value: "2", ResetAt: 1234},
	}}
	if !reflect.DeepEqual(footer, want) || card != nil {
		t.Fatalf("credits require an empty meters array and no Dashboard card: footer=%+v card=%+v", footer, card)
	}
}

func TestQuotaDisplayOverflow(t *testing.T) {
	t.Parallel()
	var plans []view.PlanQuota
	for i := 1; i <= 129; i++ {
		plans = append(plans, view.PlanQuota{InstanceID: "a", Label: "Week " + strconv.Itoa(i), WindowMinutes: 10080, RemainingPercent: new(75.0)})
	}
	plans[8].RemainingPercent = new(24.5)
	plans[8].ResetAt = 1234
	plans[128].InstanceID = "b" // Even an instance beyond both lists disambiguates labels.
	plans = append([]view.PlanQuota{{InstanceID: "a", Label: "Daily", WindowMinutes: 1440, RemainingPercent: new(40.0)}}, plans...)
	footer, card := quotaDisplay(plans)
	if footer == nil || card == nil || len(footer.Meters) != 8 || len(card.Meters) != 64 ||
		len(footer.Details) != 64 || len(card.Details) != 64 {
		t.Fatalf("expected 8/64 meters and 64 details each: footer=%+v card=%+v", footer, card)
	}
	ninth := view.PluginFooterDetail{Label: "a · Week 9", Value: "25%", Tone: "warning", ResetAt: 1234,
		Spans: []view.PluginSpan{{Text: "25%", Bold: true, Tone: "warning"}}}
	if footer.Meters[7].Label != "a · Week 8" || footer.Details[0].Label != "a · Daily" ||
		!reflect.DeepEqual(footer.Details[1], ninth) || footer.Details[63].Label != "a · Week 71" {
		t.Fatalf("footer overflow: %+v", footer)
	}
	if card.Meters[8].Percent != 24.5 || card.Meters[63].Label != "a · Week 64" || card.Details[0].Label != "a · Daily" ||
		card.Details[1].Label != "a · Week 65" || card.Details[63].Label != "a · Week 127" {
		t.Fatalf("Dashboard overflow: %+v", card)
	}
}

func TestQuotaDisplayInvisible(t *testing.T) {
	t.Parallel()
	invalid := []view.PlanQuota{
		{Label: "Unknown"},
		{Label: "", UnlimitedCredits: true},
		{Label: strings.Repeat("周", 43), Credits: new(1.0)},
		{Label: "Bad\x1b[0m", RemainingPercent: new(50.0)},
		{Label: "Bad\xff", UnlimitedCredits: true},
		{Label: "Bad\nlabel", Credits: new(0.0)},
		{Label: "Negative", WindowMinutes: 10080, RemainingPercent: new(-1.0)},
		{Label: "Over", RemainingPercent: new(101.0)},
		{Label: "NaN", WindowMinutes: 10080, RemainingPercent: new(math.NaN())},
		{Label: "Infinite", Credits: new(math.Inf(1))},
		{Label: "NaN credits", Credits: new(math.NaN())},
		{Label: "Too many digits", Credits: new(math.MaxFloat64)},
	}
	for _, plans := range [][]view.PlanQuota{nil, invalid} {
		if footer, card := quotaDisplay(plans); footer != nil || card != nil {
			t.Fatalf("no visible quota: footer=%+v card=%+v", footer, card)
		}
	}
}

func TestQuotaDisplayTextAndResetLimits(t *testing.T) {
	t.Parallel()
	label := strings.Repeat("周", 42) + "7d"
	short := strings.Repeat("周", 5) + "!"
	footer, card := quotaDisplay([]view.PlanQuota{
		{InstanceID: "work", Label: label, Short: short, WindowMinutes: 10080, RemainingPercent: new(80.0), ResetAt: 1<<53 - 1},
		{InstanceID: "bad\tname", Label: "Unsafe", Credits: new(1.0)},
		{InstanceID: "work", Label: "Long short", Short: short + "!", WindowMinutes: 10080, RemainingPercent: new(60.0), ResetAt: 1 << 53},
		{InstanceID: "work", Label: "Control", Short: "a\tb", WindowMinutes: 10080, RemainingPercent: new(50.0), ResetAt: -1},
	})
	meters := []view.PluginMeter{
		{Label: label, Short: short, Percent: 80, ResetAt: 1<<53 - 1},
		{Label: "Long short", Percent: 60},
		{Label: "Control", Percent: 50},
	}
	if footer == nil || card == nil || !reflect.DeepEqual(footer.Meters, meters) || !reflect.DeepEqual(card.Meters, meters) ||
		len(footer.Details) != 0 || len(card.Details) != 0 {
		t.Fatalf("unsafe metadata or missing valid rows: footer=%+v card=%+v", footer, card)
	}

	// An omitted instance ID cannot serve as the fallback for a long label.
	footer, _ = quotaDisplay([]view.PlanQuota{
		{Label: label, Credits: new(1.0)},
		{InstanceID: "work", Label: "Credits", Credits: new(2.0)},
	})
	if footer == nil || len(footer.Details) != 2 || footer.Details[0].Label != label || footer.Details[1].Label != "work · Credits" {
		t.Fatalf("missing instance ID: %+v", footer)
	}
}
