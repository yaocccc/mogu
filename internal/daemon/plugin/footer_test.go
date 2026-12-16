package plugin

import (
	"strings"
	"testing"
	"time"
)

func TestQuotaExample(t *testing.T) {
	m := loadExamples(t, "quota")
	if usage, accounts := m.Subscriptions(); !usage || accounts {
		t.Fatalf("quota subscriptions = %v %v", usage, accounts)
	}
	if _, groups := m.DashboardSnapshot(); len(groups) != 0 {
		t.Fatal("unexpected initial Dashboard meters", groups)
	}
	if _, f := m.SidebarSnapshot(); f.visible() {
		t.Fatal("unexpected initial footer", f)
	}
	want := Footer{Title: "QUOTA", Meters: []Meter{
		{Label: "Codex", Short: "Cx", Percent: 25.1, ResetAt: 4000000000000},
		{Label: "Claude", Short: "Cl", Percent: 25, Tone: "warning"},
		{Label: "Model", Percent: 10, Tone: "danger"},
		{Label: "Empty", Percent: 0, Tone: "danger"},
	}}
	for i := range 200 {
		m.SetPlans([]Plan{{Label: "Loading", Known: true, RemainingPercent: float64(i % 100)}})
	}
	m.SetPlans([]Plan{
		{Label: "Codex", Short: "Cx", WindowMinutes: 10080, Known: true, RemainingPercent: 25.1, ResetAt: 4000000000000},
		{Label: "Unknown"},
		{Label: "Claude", Short: "Cl", WindowMinutes: 10080, Known: true, RemainingPercent: 25},
		{Label: "Model", WindowMinutes: 10080, Known: true, RemainingPercent: 10},
		{Label: "Empty", WindowMinutes: 10080, Known: true},
	})
	wait := func(want Footer, dashboardDetails []FooterDetail) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		footer := want
		footer.Meters = footer.Meters[:min(8, len(footer.Meters))]
		for {
			_, got := m.SidebarSnapshot()
			_, groups := m.DashboardSnapshot()
			hidden := len(want.Meters) == 0 && len(groups) == 0
			shown := len(want.Meters) > 0 && len(groups) == 1 && groups[0].equal(MeterCard{ID: "quota", Title: want.Title, TitleZh: want.TitleZh,
				Popover: "hover", Meters: want.Meters, Details: dashboardDetails})
			if got.equal(footer) && (hidden || shown) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("footer = %+v; Dashboard = %+v; want %+v", got, groups, want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	wait(want, nil)

	// Only known weekly windows are compact. A zero balance is not missing.
	plans := []Plan{
		{InstanceID: "work", Provider: "test", Item: "5h", Label: "Codex 5h", Known: true, WindowMinutes: 300, RemainingPercent: 9.8, ResetAt: 5000},
		{InstanceID: "work", Provider: "test", Item: "week", Label: "Codex 7d", Known: true, WindowMinutes: 10080, RemainingPercent: 70},
		{InstanceID: "work", Provider: "test", Item: "credits", Label: "Codex credits", CreditsKnown: true},
		{InstanceID: "other", Label: "Unknown duration", Known: true, RemainingPercent: 24},
		{InstanceID: "other", Label: "Other credits", UnlimitedCredits: true},
		{InstanceID: "missing", Label: "Missing credits"},
	}
	m.SetPlans(plans)
	want.Meters = []Meter{{Label: "work · Codex 7d", Percent: 70}}
	want.Details = []FooterDetail{
		{Label: "work · Codex 5h", Value: "10%", Tone: "danger", Spans: []Span{{Text: "10%", Bold: true, Tone: "danger"}}, ResetAt: 5000},
		{Label: "work · Codex credits", Value: "0"},
		{Label: "other · Unknown duration", Value: "24%", Tone: "warning", Spans: []Span{{Text: "24%", Bold: true, Tone: "warning"}}},
		{Label: "other · Other credits", Value: "∞"},
	}
	wait(want, want.Details)
	m.SetDisabledUsage(map[string][]UsageSource{"quota": {{"work", "test", "week"}}})
	want.Meters = nil
	wait(want, nil)
	plans[2].Credits = 1.25
	m.SetPlans(plans)
	want.Details[1].Value = "1"
	wait(want, nil)
	plans[2].Credits = 1.75
	m.SetPlans([]Plan{plans[2], plans[5]})
	want.Details = []FooterDetail{{Label: "Codex credits", Value: "2"}}
	wait(want, nil)
	want.Details = nil

	// Distinguish identical window labels, cap the visible list and keep
	// long instance names from invalidating the whole footer.
	many := make([]Plan, 65)
	want.Meters = nil
	for i := range many {
		id := "personal"
		if i%2 != 0 {
			id = "work"
		}
		if i == 7 {
			id = strings.Repeat("x", 128)
		} else if i == 64 {
			id = "overflow"
		}
		many[i] = Plan{InstanceID: id, Label: "Weekly", WindowMinutes: 10080, Known: true, RemainingPercent: 75}
		label := id + " · Weekly"
		if i == 7 {
			label = id
		}
		if i < 64 {
			want.Meters = append(want.Meters, Meter{Label: label, Percent: 75})
		}
		if i >= 8 {
			want.Details = append(want.Details, FooterDetail{Label: label, Value: "75%"})
		}
	}
	m.SetPlans(many)
	wait(want, []FooterDetail{{Label: "overflow · Weekly", Value: "75%"}})
	m.SetPlans([]Plan{{Label: "Unknown"}})
	wait(Footer{}, nil)
}

func TestFooterPopoverSelection(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "other.lua", `return {id="other", setup=function(m)
		m.sidebar.footer({title="B",render=function() return {{label="Second",percent=1}} end})
	end}`)
	for _, tc := range []struct{ option, meters, want string }{
		{"", `{}`, "A"},
		{`popover="hover",`, `{}`, "A"},
		{`popover="click",`, `{}`, "A"},
		{`popover="none",`, `{}`, "B"},
		{`popover="none",`, `{{label="First",percent=2}}`, "A"},
	} {
		write(t, dir, "first.lua", `return {id="first", setup=function(m)
			m.sidebar.footer({title="A",`+tc.option+`
				render=function() return `+tc.meters+` end,
				details=function() return {{label="Detail",value="1"}} end})
		end}`)
		if err := m.Reload([]string{"other", "first"}); err != nil {
			t.Fatal(err)
		}
		if _, got := m.SidebarSnapshot(); got.Title != tc.want {
			t.Errorf("%s meters=%s: got %+v, want %s", tc.option, tc.meters, got, tc.want)
		}
	}
}

func TestFooterWinnerAndValidation(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "other.lua", `return {id="other", setup=function(m)
		m.sidebar.footer({title="B",render=function() return {{label="Second",percent=1}} end})
	end}`)
	const src = `return {id="first", setup=function(m)
		local visible = true
		m.usage.subscribe()
		m.command("hide",function() visible = false end)
		m.sidebar.footer({title="A",render=function()
			if not visible then return {} end
			local plans = m.usage.plans()
			return {{label="First",percent=plans[1].remainingPercent}}
		end})
	end}`
	write(t, dir, "first.lua", src)
	ids := []string{"other", "first"}
	m.SetPlans([]Plan{{Label: "Cached", Known: true, RemainingPercent: 42}})
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	_, f := m.SidebarSnapshot()
	if f.Title != "A" || len(f.Meters) != 1 || f.Meters[0].Percent != 42 {
		t.Fatal(f)
	}
	f.Meters[0].Percent = 0
	for _, result := range []string{
		`nil`, `{}, {}`, `{bad=1}`, `{[2]={label="x",percent=1}}`,
		`{{label="secret\n",percent=3}}`, `{{label="x",percent=0/0}}`,
		`{{label="x",percent=101}}`, `{{label="x",percent=-1}}`,
		`{{label="x",percent=0,tone="red"}}`, `{{label="x",percent=0,resetAt=0.5}}`,
		`{` + strings.Repeat(`{label="x",percent=1},`, 9) + `}`,
	} {
		write(t, dir, "first.lua", strings.Replace(src, `{{label="First",percent=plans[1].remainingPercent}}`, result, 1))
		if err := m.Reload(ids); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid result %s: %v", result, err)
		}
		if _, got := m.SidebarSnapshot(); got.Title != "A" || got.Meters[0].Percent != 42 {
			t.Fatal("lost previous footer", got)
		}
	}
	if _, err := m.Run(t.Context(), "first.hide", ""); err != nil {
		t.Fatal(err)
	}
	if _, got := m.SidebarSnapshot(); got.Title != "B" {
		t.Fatal("empty winner did not yield slot", got)
	}
}
