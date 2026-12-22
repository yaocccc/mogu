package plugin

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestForwardNativeScope(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m)
		local function handler(c)
			if c.forward_native then c:forward_native() else c:notify("unavailable") end
		end
		m.command("go",handler)
		m.bind("header.ctx_stat",{command="go"})
		m.action("private",handler)
		m.dashboard.register("card",{title="Test",render=function()
			return {{kind="list",rows={
				{text="A",on={click={label="Go",command="go"}}},
				{text="B",on={click={label="Go",action="private"}}}
			}}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	run(t, m, "demo.go", "", Result{ForwardNative: true})
	_, bindings := m.Registry()
	b := bindings[contextHost]
	got, err := m.RunCommand(t.Context(), b.Command, "", b.ID, nil)
	require.NoError(t, err)
	want := Result{Notify: "unavailable"}
	require.That(t, got == want, got)
	card := m.Cards()[0]
	rows := tasks(t, card)
	require.That(t, len(rows) == 2)
	for _, row := range rows {
		got, err := m.Act(t.Context(), card.ID, row.Action.ID)
		require.NoError(t, err)
		require.That(t, got == want, got)
	}
}

func TestForwardNativeRestrictions(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m)
		local saved
		m.command("go",function(c)
			local a=c.args
			if a=="save" then saved=c; return end
			if a=="late" then saved:forward_native(); return end
			if a=="payload" then c:forward_native("/other"); return end
			if a=="empty" then c:set_editor("") end
			if a=="twice" then c:forward_native() end
			if a=="self" then c.forward_native({}); return end
			local function output()
				if a=="notify" then c:notify("message")
				elseif a=="editor" then c:set_editor("draft")
				else c:open({kind="modal",title="Test",blocks={{kind="text",text="Body"}}}) end
			end
			if a=="notify" or a=="editor" or a=="open" then output() end
			c:forward_native()
			if a=="after" then c:notify("message") end
			if a=="draft" then c:set_editor("draft") end
			if a=="modal" then output() end
		end)
	end}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	run(t, m, "demo.go", "save", Result{})
	for _, args := range []string{"late", "payload", "self", "empty", "twice", "notify", "editor", "open", "after", "draft", "modal"} {
		got, err := m.Run(t.Context(), "demo.go", args)
		require.That(t, err != nil && got == (Result{}), args, got, err)
	}
}
