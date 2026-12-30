package plugin

import (
	"encoding/json"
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

func TestBlockLimits(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	for _, expr := range []string{
		`{{kind="line",text="bad",tone="css"}}`,
		`{{kind="line",text="x",html=true}}`,
		`{{kind="text",text="x",markdown="y"}}`,
		`{{kind="list",rows={{text="a",key="x"},{text="b",key="x"}}}}`,
		`{{kind="list",rows={{text="a",checked=1}}}}`,
		`{{kind="list",rows={{text="a",on={click={command="go"}}}}}}`,
		`{{kind="button",label="Run"}}`,
		`{{kind="line",text="x",key="a"},{kind="text",text="y",key="a"}}`,
		`{{kind="line",text="bad"},extra=true}`,
		`{[2]={kind="text",text="sparse"}}`,
		`{{kind="meter",label="n",percent=0/0}}`,
		`{{kind="meter",label="n",percent=-1}}`,
		`{{kind="meter",label="n",percent=1,resetAt=1.2}}`,
		`{{kind="list",rows={{text="a",timer={startedAt=2,finishedAt=1}}}}}`,
		`{{kind="list",rows={{text="a",open={kind="unknown",task=1}}}}}`,
		`{{kind="section",label="t",blocks={{kind="tabs",tabs={{key="a",title="A",blocks={}}}}}}}`,
		`{{kind="table",table={{"x","y"},{"z"}}}}`,
		`{{kind="table",table={{1}}}}`,
		`(function() local s={text="x"};return {{kind="line",spans={s,s}}} end)()`,
		`(function() local a={};a[1]={kind="section",label="x",blocks=a};return a end)()`,
		`(function() local a={}; for i=1,7 do a={{kind="section",label="x",blocks=a}} end;return a end)()`,
		`(function() local a={}; for i=1,129 do a[i]={kind="line",text="x"} end;return a end)()`,
		// The body fits alone; including the escaped fallback exceeds 24 KiB.
		`{{kind="text",text=string.rep("&",2048)}}`,
		// Markdown blocks that become blank after stripping delimiters.
		`{{kind="markdown",text="` + "`   `" + `"}}`,
		`{{kind="markdown",text="` + "`\\t\\n`" + `"}}`,
		`{{kind="text",text="ok"},{kind="markdown",text="` + "`  `" + `"}}`,
	} {
		_, err := parseSummary(Card{}, inlineTable(t, L, expr))
		require.That(t, err == errBlocks, "accepted invalid summary", expr)
	}
	for _, expr := range []string{
		`{{kind="text",text=string.rep("&",64000)}}`,
		`(function() local a={}; for i=1,5 do a[i]={kind="text",text=string.rep("x",64000)} end;return a end)()`,
		`{{kind="line",text="a",on={click={command="a",label="A"}}}}`,
		`{{kind="tabs",tabs={{key="k",title="K",blocks={{kind="list",rows={{text="a",actions={{action="a",label="A"}}}}}}}}}}`,
		`{{kind="tabs",tabs={{key="k",title="K",blocks={}},{key="k",title="K",blocks={}}}}}`,
		`{{kind="text",text="ok"},{kind="markdown",text="` + "`` ``" + `"}}`,
	} {
		_, err := parseOpen(inlineTable(t, L, `{kind="modal",title="Test",blocks=`+expr+`}`))
		require.That(t, err == errBlocks, "accepted invalid panel", expr)
	}
}

func TestSummaryBlockBudget(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	_, err := parseSummary(Card{}, inlineTable(t, L, `(function() local a={}; for i=1,5 do a[i]={kind="text",text=string.rep("x",1800)} end;return a end)()`))
	require.NoError(t, err)
}

func TestSummaryTableFallback(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	card, err := parseSummary(Card{}, inlineTable(t, L, `{{kind="table",table={{"A","B"},{"1","2"}}}}`))
	require.NoError(t, err)
	require.That(t, card.Text == "A | B\n1 | 2", card.Text)
}

func TestBlockReadOnly(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	v := inlineTable(t, L, `{kind="modal",title="Test",blocks={{kind="tabs",tabs={{key="a",title="Detail",blocks={
		{kind="section",label="Tasks",collapsed=true,blocks={{kind="list",rows={{
			key="1",text="Task",hint="help",meta={{text="running",tone="dim"}},marker={{text="+"}},markerLabel="Add",
			timer={startedAt=123},collapsed=true,blocks={{kind="markdown",text="**OK**"},{kind="code",text="*literal*"},{kind="output",text="line 1\nline 2"}}
		}}}}}
	}}}}}}`)
	got, err := parseOpen(v)
	require.NoError(t, err)
	var panel struct{ Blocks []block }
	require.NoError(t, json.Unmarshal([]byte(got), &panel))
	tab := panel.Blocks[0].Tabs[0]
	require.That(t, tab.Key == "a" && tab.Title == "Detail" && tab.Blocks[0].Collapsed)
	row := tab.Blocks[0].Blocks[0].Rows[0]
	require.That(t, row.Collapsed && row.Checked == nil && row.Timer.StartedAt == 123 && row.Hint[0].Text == "help" && row.Meta[0].Tone == "dim" && row.MarkerLabel == "Add")
	require.That(t, row.Blocks[0].Spans[0].Bold && row.Blocks[1].Text == "*literal*" && row.Blocks[2].Kind == "output")
}
