package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginOpenBounds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	const script = `return {id="demo",description="Test",onLoad=function(m)
		m.command("show",function(c)
			local function repeated(n, make)
				local items={}
				for i=1,n do items[i]=make() end
				return items
			end
			local function span() return {text="a",tone="accent",bold=true} end
			local function line() return {kind="text",text="界\n\ttext"} end
			local a=c.args
			local b={kind="text",spans=repeated(64,span)}
			local blocks={b,line()}
			if a=="spans" then b.spans[65]=span()
			elseif a=="mixed" then b.text="abc"
			elseif a=="tone" then b.spans[1].tone="blue"
			elseif a=="empty" then b.spans[1].text=""
			elseif a=="extra" then b.rows={}
			elseif a=="escape" then blocks[1]={kind="heading",text="\027[31m"}
			elseif a=="meter" then blocks[1]={kind="meter",label="usage",percent=101}
			elseif a=="table" then blocks[1]={kind="table",table={{"a","b"},{"a"}}}
			elseif a=="columns" then blocks[1]={kind="table",table={repeated(33,function() return "a" end)}}
			elseif a=="blocks" then blocks=repeated(129,line)
			elseif a=="tabs" then blocks[1]={kind="tabs",tabs={{key="x",title="Tab",blocks={line()}},{key="x",title="Again",blocks={line()}}}}
			end
			c:open({kind="modal",title="Test",blocks=blocks})
		end)
	end}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "demo.lua"), []byte(script), 0600))
	m := plugin.New(dir, nil)
	t.Cleanup(m.Close)
	require.NoError(t, m.Reload([]string{"demo"}))
	for _, bad := range []string{"spans", "mixed", "tone", "empty", "extra", "escape", "meter", "table", "columns", "blocks", "tabs"} {
		r, err := m.Run(t.Context(), "demo.show", bad)
		require.That(t, err != nil && r == (plugin.Result{}), bad, err)
	}
	r, err := m.Run(t.Context(), "demo.show", "")
	require.NoError(t, err)
	var open view.PluginView
	require.NoError(t, json.Unmarshal([]byte(r.Open), &open))
	require.That(t, len(open.Blocks[0].Spans) == 64 && open.Blocks[0].Spans[0].Bold && open.Blocks[1].Text == "界\n\ttext")
	var text strings.Builder
	for _, span := range open.Blocks[0].Spans {
		text.WriteString(span.Text)
	}
	require.That(t, open.Title == "Test" && text.String() == strings.Repeat("a", 64) && r.Notify == "")
}
