package plugin

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"

	"github.com/yaocccc/mogu/internal/require"
)

func cardBlocks(t *testing.T, c Card) []block {
	t.Helper()
	var b []block
	require.NoError(t, json.Unmarshal([]byte(c.Blocks), &b))
	return b
}

func TestBlockCardTransaction(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "a.lua", `return {id="a",description="Test",onLoad=function(m)
		m.command("breakit",function(c) m.state.save({bad=true}); c:notify("private") end)
		m.command("check",function(c) assert(not m.state.read().bad) end)
		m.dashboard.register("hidden",{title="Hidden",render=function() return {} end})
		m.dashboard.register("info",{title="Info",render=function()
			if m.state.read().bad then return {{kind="meter",label="private",percent=101}} end
			return {{kind="field",label="Name",markdown="**Test**"},
				{kind="meter",label="Progress",percent=0,resetAt=1730000000000},
				{kind="table",table={{"A","B"},{"1","2"}}}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"a"}))
	before := m.Cards()
	require.That(t, len(before) == 1 && strings.Contains(before[0].Text, "Name: Test") && strings.Contains(before[0].Text, "Progress: 0%") && strings.Contains(before[0].Text, "2"), before)
	r, err := m.Run(t.Context(), "a.breakit", "")
	require.That(t, err != nil && !strings.Contains(err.Error(), "private") && r == (Result{}) && m.Cards()[0].Text == before[0].Text, err)
	run(t, m, "a.check", "", Result{})
}

func TestBlockPrivateBindingChange(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "a.lua", `return {id="a",description="Test",onLoad=function(m)
		local arg="private"
		m.command("set",function(c) arg=c.args end)
		m.action("run",function(c) c:notify(c.args) end)
		m.dashboard.register("info",{title="Info",render=function()
			local btn={kind="button",key="run",label="Go",on={click={action="run",args=arg}}}
			return {{kind="section",label="Outer",blocks={{kind="list",rows={
				{key="row",text="Row",blocks={btn}}
			}}}}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"a"}))
	action := func() string {
		c := m.Cards()[0]
		require.That(t, !strings.Contains(c.Blocks, "private") && c.Text == "Outer\nRow\nGo")
		return cardBlocks(t, c)[0].Blocks[0].Rows[0].Blocks[0].Action.ID
	}
	old := action()
	_, err := m.Run(t.Context(), "a.set", "bad\nargument")
	require.That(t, err != nil && action() == old, "bad render disturbed published action")
	run(t, m, "a.set", "private", Result{})
	require.That(t, action() == old)
	run(t, m, "a.set", "private2", Result{})
	current := action()
	require.That(t, current != "" && current != old)
	for _, id := range []string{old, current + "x", "run"} {
		_, err = m.Act(t.Context(), "a.info", id)
		require.That(t, err == errAction)
	}
	r, err := m.Act(t.Context(), "a.info", current)
	require.That(t, err == nil && r.Notify == "private2")
}

func TestBlockNestedButtonRowIdentity(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "a.lua", `return {id="a",description="Test",onLoad=function(m)
		local name, order = "A", "normal"
		m.command("rename",function(c) name=c.args end)
		m.command("order",function(c) order=c.args end)
		m.action("erase",function(c) c:notify(name) end)
		m.dashboard.register("info",{title="Info",render=function()
			local function item(key, text)
				return {key=key,text="删除 "..text,blocks={
					{kind="button",key="delete",label="Go",on={click={action="erase",args="private"}}}
				}}
			end
			local a, b = item("target",name), item("other","C")
			local rows = {a,b}
			if order=="swap" then rows={b,a} end
			if order=="insert" then rows={item("extra","D"),b,a} end
			return {{kind="list",key="items",rows=rows}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"a"}))
	ids := func(keys string) map[string]string {
		t.Helper()
		card := m.Cards()[0]
		require.That(t, !strings.Contains(card.Blocks, `"erase"`) && !strings.Contains(card.Blocks, `"private"`))
		got := map[string]string{}
		var order []string
		for _, r := range tasks(t, card) {
			order = append(order, r.Key)
			got[r.Key] = r.Blocks[0].Action.ID
		}
		require.That(t, strings.Join(order, " ") == keys && got["target"] != "" && got["other"] != "")
		return got
	}
	first := ids("target other")
	run(t, m, "a.rename", "B", Result{})
	require.That(t, strings.Contains(m.Cards()[0].Text, "删除 B"))
	result, err := m.Act(t.Context(), "a.info", first["target"])
	require.That(t, err == errAction && result == (Result{}), "old button targeted replacement", result, err)
	second := ids("target other")
	require.That(t, second["other"] == first["other"])
	result, err = m.Act(t.Context(), "a.info", second["target"])
	require.That(t, err == nil && result.Notify == "B")
	for _, tc := range []struct{ mode, keys string }{
		{"swap", "other target"}, {"insert", "extra other target"}, {"swap", "other target"},
	} {
		run(t, m, "a.order", tc.mode, Result{})
		got := ids(tc.keys)
		require.That(t, got["target"] == second["target"] && got["other"] == second["other"], tc.mode)
	}
	run(t, m, "a.rename", "A", Result{})
	for _, old := range []string{first["target"], second["target"]} {
		_, err = m.Act(t.Context(), "a.info", old)
		require.That(t, err == errAction, "stale button revived")
	}
}

func TestBlockLimits(t *testing.T) {
	t.Parallel()
	L := lua.NewState()
	defer L.Close()
	for _, tc := range []struct {
		area int
		expr string
	}{
		{dashboard, `{{kind="line",text="bad",tone="css"}}`},
		{dashboard, `{{kind="line",text="x",html=true}}`},
		{dashboard, `{{kind="line",text="x",key="a"},{kind="text",text="y",key="a"}}`},
		{dashboard, `{{kind="line",text="bad"},extra=true}`},
		{dashboard, `{[2]={kind="text",text="sparse"}}`},
		{dashboard, `{{kind="meter",label="n",percent=0/0}}`},
		{dashboard, `{{kind="meter",label="n",percent=-1}}`},
		{dashboard, `{{kind="meter",label="n",percent=1,resetAt=1.2}}`},
		{dashboard, `{{kind="list",rows={{text="a",timer={startedAt=2,finishedAt=1}}}}}`},
		{dashboard, `{{kind="list",rows={{text="a",open={kind="unknown",task=1}}}}}`},
		{dashboard, `{{kind="section",label="t",blocks={{kind="tabs",tabs={{key="a",title="A",blocks={}}}}}}}`},
		{sidebar, `{{kind="list",rows={{text="x",blocks={{kind="table",table={{"x"}}}}}}}}`},
		{dashboard, `{{kind="table",table={{"x","y"},{"z"}}}}`},
		{dashboard, `{{kind="table",table={{1}}}}`},
		{dashboard, `(function() local s={text="x"};return {{kind="line",spans={s,s}}} end)()`},
		{dashboard, `(function() local a={};a[1]={kind="section",label="x",blocks=a};return a end)()`},
		{dashboard, `(function() local a={}; for i=1,7 do a={{kind="section",label="x",blocks=a}} end;return a end)()`},
		{dashboard, `(function() local a={}; for i=1,129 do a[i]={kind="line",text="x"} end;return a end)()`},
		// Bodies fit alone; including the escaped fallback exceeds 24/16 KiB.
		{dashboard, `{{kind="text",text=string.rep("&",2048)}}`},
		{sidebar, `(function() local a={}; for i=1,5 do a[i]={kind="text",text=string.rep("<",512)} end;return a end)()`},
		{container, `{{kind="text",text=string.rep("&",64000)}}`},
		{container, `(function() local a={}; for i=1,5 do a[i]={kind="text",text=string.rep("x",64000)} end;return a end)()`},
		{container, `{{kind="line",text="a",on={click={command="a",label="A"}}}}`},
		{container, `{{kind="tabs",tabs={{key="k",title="K",blocks={{kind="list",rows={{text="a",actions={{action="a",label="A"}}}}}}}}}}`},
		{container, `{{kind="tabs",tabs={{key="k",title="K",blocks={}},{key="k",title="K",blocks={}}}}}`},
		// Markdown blocks that become blank after stripping delimiters.
		{dashboard, `{{kind="markdown",text="` + "`   `" + `"}}`},
		{dashboard, `{{kind="markdown",text="` + "`\\t\\n`" + `"}}`},
		{dashboard, `{{kind="text",text="ok"},{kind="markdown",text="` + "`  `" + `"}}`},
		{container, `{{kind="text",text="ok"},{kind="markdown",text="` + "`` ``" + `"}}`},
	} {
		p := blockParser{area: tc.area}
		v := inlineTable(t, L, tc.expr)
		_, err := p.parse(v)
		require.That(t, err == errBlocks, "accepted invalid tree", tc.expr)
	}
}

func TestBlockCardBudgets(t *testing.T) {
	t.Parallel()
	// Private arguments count against the 16/8 KiB input limits even
	// though they contribute nothing to the encoded card.
	m, dir := newTestManager(t)
	for _, tc := range []struct {
		area  string
		count int
	}{{"dashboard", 4}, {"sidebar", 2}} {
		load := func(size int) error {
			write(t, dir, "a.lua", fmt.Sprintf(`return {id="a",description="Test",onLoad=function(m)
				m.action("go",function() end)
				m.%s.register("info",{title="Info",render=function()
					local a={}
					for i=1,%d do
						a[i]={kind="button",label="Go",on={click={action="go",args="%s"}}}
					end
					return a
				end})
			end}`, tc.area, tc.count, strings.Repeat("x", size)))
			return m.Reload([]string{"a"})
		}
		require.NoError(t, load(4000))
		require.That(t, load(4096) != nil, "accepted oversized Lua input", tc.area)
	}

	// These used to hit the input limits only after encoding and fallback.
	L := lua.NewState()
	defer L.Close()
	for _, tc := range []struct {
		area int
		expr string
	}{
		{dashboard, `(function() local a={}; for i=1,5 do a[i]={kind="text",text=string.rep("x",1800)} end;return a end)()`},
		{sidebar, `(function() local a={}; for i=1,3 do a[i]={kind="text",text=string.rep("<",512)} end;return a end)()`},
	} {
		p := blockParser{area: tc.area}
		_, err := p.parse(inlineTable(t, L, tc.expr))
		require.NoError(t, err)
	}
}

func TestBlockSidebarFallback(t *testing.T) {
	t.Parallel()
	L := lua.NewState()
	defer L.Close()
	for _, tc := range []struct{ expr, want string }{
		{`{{kind="text",text="a\nb\nc"},{kind="text",text="d\ne"}}`, "a\nb\nc\n…"},
		{`{{kind="list",rows={{text="Task",hint=string.rep("中",170)}}}}`, "Task " + strings.Repeat("中", 168) + "…"},
		// Single line at exact 512-byte limit fits without ellipsis.
		{`{{kind="text",text=string.rep("a",512)}}`, strings.Repeat("a", 512)},
		// Multiline first line at 508 bytes fits with "\n…" (512 bytes).
		{`{{kind="text",text=string.rep("a",508)},{kind="text",text="next"}}`, strings.Repeat("a", 508) + "\n…"},
		// Multiline first line at 509-512 bytes must keep a trailing ellipsis.
		{`{{kind="text",text=string.rep("a",509)},{kind="text",text="next"}}`, strings.Repeat("a", 509) + "…"},
		{`{{kind="text",text=string.rep("a",510)},{kind="text",text="next"}}`, strings.Repeat("a", 509) + "…"},
		{`{{kind="text",text=string.rep("a",511)},{kind="text",text="next"}}`, strings.Repeat("a", 509) + "…"},
		{`{{kind="text",text=string.rep("a",512)},{kind="text",text="next"}}`, strings.Repeat("a", 509) + "…"},
		// Multi-byte UTF-8 multiline first line (511 bytes) trims cleanly on a rune boundary with ellipsis.
		{`{{kind="text",text="a"..string.rep("中",170)},{kind="text",text="next"}}`, "a" + strings.Repeat("中", 169) + "…"},
	} {
		p := blockParser{area: sidebar}
		_, err := p.parse(inlineTable(t, L, tc.expr))
		require.NoError(t, err)
		require.Thatf(t, p.card.Text == tc.want && len(p.card.Text) <= 512, "expr=%s got len=%d %q, want %q", tc.expr, len(p.card.Text), p.card.Text, tc.want)
	}
}

func TestBlockReadOnly(t *testing.T) {
	t.Parallel()
	L := lua.NewState()
	defer L.Close()
	p := blockParser{area: container}
	v := inlineTable(t, L, `{{kind="tabs",tabs={{key="a",title="Detail",blocks={
		{kind="section",label="Tasks",collapsed=true,blocks={{kind="list",rows={{
			key="1",text="Task",hint="help",meta={{text="running",tone="dim"}},marker={{text="+"}},markerLabel="Add",
			timer={startedAt=123},collapsed=true,blocks={{kind="markdown",text="**OK**"},{kind="code",text="*literal*"},{kind="output",text="line 1\nline 2"}}
		}}}}}
	}}}}}`)
	got, err := p.parse(v)
	require.NoError(t, err)
	var blocks []block
	require.NoError(t, json.Unmarshal([]byte(got), &blocks))
	tab := blocks[0].Tabs[0]
	require.That(t, tab.Key == "a" && tab.Title == "Detail" && tab.Blocks[0].Collapsed)
	row := tab.Blocks[0].Blocks[0].Rows[0]
	require.That(t, row.Collapsed && row.Checked == nil && row.Timer.StartedAt == 123 && row.Hint[0].Text == "help" && row.Meta[0].Tone == "dim" && row.MarkerLabel == "Add")
	require.That(t, row.Blocks[0].Spans[0].Bold && row.Blocks[1].Text == "*literal*" && row.Blocks[2].Kind == "output")
}

func TestBlockCardRejectLegacy(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	for _, expr := range []string{`"legacy"`, `{text="legacy"}`, `{text="legacy",checklist=true,actions={}}`} {
		write(t, dir, "a.lua", `return {id="a",description="Test",onLoad=function(m)
			m.dashboard.register("info",{title="Info",render=function() return `+expr+` end}) end}`)
		require.That(t, m.Reload([]string{"a"}) != nil, "accepted", expr)
	}
}
