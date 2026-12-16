//go:build linux

package daemon_test

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginPresentationOverWire(t *testing.T) {
	f := extensionFixture(t, "ui", []byte(`return {id="ui",setup=function(m)
		m.action("open",function(c) c:notify(c.args) end)
		m.sidebar.register("item",{title="Item",render=function()
			return {markdown="**Task**",checklist=true,actions={
				{spans={{text="Task",underline=true}},label="Done",checked=false,action="open",args="task",deleteAction="open"}
			}}
		end})
		local meters = {{label="Weekly",percent=80}}
		m.command("hide",function() meters = {} end)
		m.sidebar.footer({title="Footer",variant="minimal",popover="none",render=function() return meters end,
			details=function() return {{label="Day",markdown="**5**",tone="warning",resetAt=42}} end})
		m.dashboard.register("item",{title="Item",render=function()
			return {text="Launch",tone="accent",actions={{markdown="**Run**",label="Go",action="open",args="button"}}}
		end})
		m.dashboard.meters({title="Meters",variant="compact",popover="click",
			render=function() return {{label="Quota",percent=20}} end,
			details=function() return {{label="Week",spans={{text="2",tone="success"}},tone="danger"}} end})
		m.command("panel",function(c) c:panel({title="Panel",tabs={{title="Tab",
			blocks={{kind="heading",markdown="**Status**"},{kind="meter",text="Load",value=0.5,tone="muted"}},
			items={{title="Item",detail={{kind="text",spans={{text="X",code=true},{text="Y",strike=true}}}}}}
		}}}) end)
	end}`))
	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, len(info.PluginSidebar) == 1 && info.PluginFooter != nil)
	card := info.PluginSidebar[0]
	require.That(t, card.Checklist && card.Text == "Task" && card.Spans[0].Bold && len(card.Actions) == 1)
	row := card.Actions[0]
	require.That(t, row.Checked != nil && !*row.Checked && row.Text == "Task" && row.Spans[0].Underline && row.DeleteActionID != "")
	footer := info.PluginFooter
	require.That(t, footer.Variant == "minimal" && footer.Popover == "none" && len(footer.Meters) == 1 && len(footer.Details) == 1)
	detail := footer.Details[0]
	require.That(t, detail.Label == "Day" && detail.Value == "5" && detail.Spans[0].Bold && detail.Tone == "warning" && detail.ResetAt == 42)
	// A details-only footer has no trigger when its popover is disabled.
	callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "ui.hide"})
	require.That(t, callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginFooter == nil)
	dash := callResult[view.Dashboard](w, proto.MethodDashboardSubscribe, proto.DashboardSubscribeParams{Passive: true})
	require.That(t, len(dash.PluginCards) == 1 && len(dash.PluginMeters) == 1)
	card = dash.PluginCards[0]
	require.That(t, card.Text == "Launch" && card.Spans[0].Tone == "accent" && len(card.Actions) == 1)
	row = card.Actions[0]
	require.That(t, row.Text == "Run" && row.Spans[0].Bold && row.Checked == nil && row.Label == "Go")
	result := callResult[proto.PluginRunResult](w, proto.MethodPluginsAct, proto.PluginActParams{CardID: card.ID, ActionID: row.ID})
	require.That(t, result.Notify == "button")
	group := dash.PluginMeters[0]
	require.That(t, group.Variant == "compact" && group.Popover == "click" && len(group.Details) == 1)
	detail = group.Details[0]
	require.That(t, detail.Label == "Week" && detail.Value == "2" && detail.Spans[0].Tone == "success" && detail.Tone == "danger")
	panel := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "ui.panel"}).Panel
	require.That(t, panel != nil && len(panel.Tabs) == 1)
	tab := panel.Tabs[0]
	require.That(t, len(tab.Blocks) == 2 && tab.Blocks[0].Text == "Status" && tab.Blocks[0].Spans[0].Bold &&
		tab.Blocks[1].Text == "Load" && tab.Blocks[1].Spans[0].Tone == "muted" && tab.Blocks[1].Value == 0.5)
	block := tab.Items[0].Detail[0]
	require.That(t, block.Text == "XY" && slices.Equal(block.Spans, []view.PluginSpan{{Text: "X", Code: true}, {Text: "Y", Strike: true}}))
}
