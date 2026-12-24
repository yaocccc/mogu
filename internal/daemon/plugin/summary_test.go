package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestSummaryWidgets(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m)
		m.summary.register("empty", {title="Empty", render=function() return {} end})
		m.summary.register("busy", {title="Busy", render=function() error("not at load") end})
	end}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	require.That(t, slices.Equal(m.Widgets(), []Widget{
		{Kind: "summary", ID: "demo.busy", Title: "Busy"},
		{Kind: "summary", ID: "demo.empty", Title: "Empty"},
	}), m.Widgets())
	require.That(t, len(m.Cards())+len(m.Sidebar()) == 0, "summaries published as ordinary cards")
}

func TestSummaryRender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, dir := newTestManager(t)
		var changes atomic.Int32
		gate := make(chan struct{})
		m.SetSummaryChanged(func() {
			m.Widgets()
			changes.Add(1)
			<-gate // invalidation must not block the worker or its caller
		})
		write(t, dir, "config.json", `{"demo":{"prefix":"cfg"}}`)
		write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m)
			local renders, backend=0, "none"
			m.command("save",function() m.state.save({n=7}) end)
			m.command("fail",function() error("private") end)
			m.action("inc",function() m.state.save({n=m.state.read().n+1}) end)
			m.on("turn.completed",function(e) backend=e.backend end)
			m.dashboard.register("a",{title="Dashboard",render=function()
				renders=renders+1
				return {{kind="button",label="Go",on={click={action="inc"}}}}
			end})
			m.summary.register("z",{title="Z",render=function(c)
				c.session.stats.n=99
				return {{kind="text",text=c.logicalId}}
			end})
			m.summary.register("a",{title="A",render=function(c)
				for k in pairs(c) do assert(k=="logicalId" or k=="session") end
				return {{kind="field",label=m.config.prefix,text=backend..":"..m.state.read().n..":"..c.session.stats.n..":"..renders}}
			end})
		end}`)
		require.NoError(t, m.Reload([]string{"demo"}))
		run(t, m, "demo.save", "", Result{})
		close(gate)
		_, err := m.Run(t.Context(), "demo.fail", "")
		require.That(t, err != nil)
		card := m.Cards()[0]
		check := func(id, want string, count int32) {
			t.Helper()
			got, err := m.Summaries(t.Context(), id, json.RawMessage(`{"stats":{"n":3}}`))
			require.NoError(t, err)
			require.That(t, len(got) == 2 && got[0].ID == "demo.a" && got[0].Title == "A" &&
				got[0].Source == nil && got[0].Text == want && got[1].ID == "demo.z" && got[1].Text == id, got)
			require.That(t, cardBlocks(t, got[0].Card)[0].Kind == "field")
			synctest.Wait()
			require.That(t, changes.Load() == count && slices.Equal(m.Cards(), []Card{card}), changes.Load(), m.Cards())
		}
		check("session1", "cfg: none:7:3:2", 1)
		check("session2", "cfg: none:7:3:2", 1)
		_, err = m.Act(t.Context(), card.ID, cardBlocks(t, card)[0].Action.ID)
		require.NoError(t, err)
		m.emit("turn.completed", map[string]string{"backend": "pi"}, nil)
		check("session1", "cfg: pi:8:3:4", 3)
	})
}

func TestSummaryReadOnly(t *testing.T) {
	m := panelPlugin(t, `
		local function add(id,fn) m.summary.register(id,{title=id,render=fn}) end
		m.command("run",function() end)
		add("a",function() error("private") end)
		add("b",function() return {} end)
		add("c",function() m.state.save({bad=true}); return {{kind="text",text="saved"}} end)
		add("d",function() return {{kind="button",label="Run",on={click={command="run"}}}} end)
		add("e",function() return {{kind="list",rows={{text="row",actions={{label="Run",command="run"}}}}}} end)
		add("f",function() return {{kind="meter",label="Run",percent=1,on={click={command="run"}}}} end)
		add("g",function() local s="x"; for i=1,12 do s=s..s end; return {{kind="text",text=s}} end)
		add("h",function() assert(not m.state.read().bad); return {{kind="list",rows={{text="ok",checked=true}}}} end)`)
	got, err := m.Summaries(t.Context(), "one", json.RawMessage(`{}`))
	require.NoError(t, err)
	require.That(t, len(got) == 1 && got[0].ID == "demo.h" && got[0].Text == "✓ ok", got)
}

func TestSummaryDeadline(t *testing.T) {
	m := panelPlugin(t, `
		m.summary.register("slow",{title="Slow",render=function() while true do end end})
		m.summary.register("quick",{title="Quick",render=function() return {{kind="text",text="ok"}} end})`)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, err := m.Summaries(ctx, "one", json.RawMessage(`{}`))
	require.NoError(t, err)
	require.That(t, len(got) == 1 && got[0].ID == "demo.quick", got)
	cancel()
	_, err = m.Summaries(ctx, "two", nil)
	require.That(t, errors.Is(err, context.Canceled), err)
}

func TestSummaryBusyVM(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		gate, release := context.WithCancel(t.Context())
		var pause atomic.Bool
		m := New(dir, func() {
			if pause.Load() {
				<-gate.Done()
			}
		})
		defer m.Close()
		defer release()
		view := &testToolView{kind: "summary", Name: "update_plan"}
		m.SetToolViewHost(func(_, _ string, _ []byte) (ToolView, error) { return view, nil }, nil)
		write(t, dir, "busy.lua", `return {id="busy",description="Test",onLoad=function(m)
			local value, renders="before",0
			m.on("turn.completed",function() value="after" end)
			m.dashboard.register("a",{title="A",render=function() return {{kind="text",text=value}} end})
			m.summary.register("b",{title="B",render=function()
				renders=renders+1
				return {{kind="text",text=value..renders}}
			end})
		end}`)
		write(t, dir, "quick.lua", `return {id="quick",description="Test",onLoad=function(m)
			m.summary.register("a",{title="A",render=function() return {{kind="text",text="ok"}} end})
		end}`)
		write(t, dir, "src.lua", `return {id="src",description="Test",onLoad=function(m)
			m.summary.register("plan",{title="Plan",source={tool="update_plan"}})
		end}`)
		require.NoError(t, m.Reload([]string{"busy", "quick", "src"}))
		pause.Store(true)
		m.emit("turn.completed", nil, nil)
		synctest.Wait() // busy is blocked publishing its dashboard, before the summary job.
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		got, err := m.Summaries(ctx, "one", json.RawMessage(`{}`))
		require.NoError(t, err)
		require.That(t, ctx.Err() == nil && len(got) == 2 && got[0].ID == "quick.a" && got[0].Text == "ok" && got[1].Source == view, got)

		// A shorter parent deadline must discard even the completed results.
		short, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer stop()
		got, err = m.Summaries(short, "two", json.RawMessage(`{}`))
		require.That(t, errors.Is(err, context.DeadlineExceeded) && got == nil, err, got)

		// Adding then removing a VM restores the map, but not the generation.
		write(t, dir, "extra.lua", `return {id="extra",description="Test"}`)
		done := make(chan struct{})
		go func() {
			got, err = m.Summaries(t.Context(), "stale", json.RawMessage(`{}`))
			close(done)
		}()
		synctest.Wait()
		for _, enabled := range []bool{true, false} {
			require.NoError(t, m.SetEnabled("extra", enabled, func() error { return nil }))
		}
		<-done
		require.That(t, errors.Is(err, errClosed) && got == nil, err, got)
		release()
		got, err = m.Summaries(t.Context(), "three", json.RawMessage(`{}`))
		require.NoError(t, err)
		require.That(t, len(got) == 3 && got[0].Text == "after1", got) // expired jobs never ran
	})
}

func TestSummaryInvalidRegistration(t *testing.T) {
	m, dir := newTestManager(t)
	for _, code := range []string{
		`add("a",{})`, `add("a",{render=fn})`, `add("bad.id",spec)`, `add("a",spec,1)`,
		`add("a",{title="a",render=fn,source={}})`, `add("a",{title="a",render=fn,source=false})`,
		`add("a",{title="a",source={}})`, `add("a",{title="a",render="x"})`,
		`add("a",{title="a",render=fn,other=true})`, `add("a",spec); add("a",spec)`,
		`spec.emptyText=1; add("a",spec)`, `spec.emptyText="  "; add("a",spec)`,
		`spec.emptyText="x\ny"; add("a",spec)`, `spec.countRows="true"; add("a",spec)`,
		`spec.title="x\ny"; add("a",spec)`, `spec.title="x\ty"; add("a",spec)`,
		`spec.title="x` + "\u2028" + `y"; add("a",spec)`,
		`spec.title="` + strings.Repeat("x", 129) + `"; add("a",spec)`,
		`for i=1,9 do add("a"..i,spec) end`,
	} {
		write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m)
			local add=m.summary.register; local fn=function() return {} end
			local spec={title="title",render=fn}; `+code+` end}`)
		require.Thatf(t, errors.Is(m.Reload([]string{"demo"}), errOnLoad), "accepted %s", code)
	}
}

func TestSummarySource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, dir := newTestManager(t)
		view := &testToolView{kind: "summary", Name: "update_plan"}
		var changes atomic.Int32
		m.SetSummaryChanged(func() { changes.Add(1) })
		calls := 0
		m.SetToolViewHost(func(id, kind string, raw []byte) (ToolView, error) {
			calls++
			var src struct {
				Driver []string
				Tool   string
				When   map[string]string
				Card   struct{ Blocks []map[string]string }
			}
			if err := json.Unmarshal(raw, &src); err != nil {
				return nil, err
			}
			if src.Tool == "bad" {
				return nil, errors.New("private validator error")
			}
			if id != "demo" || kind != "summary" || !slices.Equal(src.Driver, []string{"pi"}) ||
				src.Tool != "update_plan" || src.When["status"] != "done" || len(src.Card.Blocks) != 1 ||
				src.Card.Blocks[0]["kind"] != "text" {
				t.Errorf("unexpected source %s %s: %s", id, kind, raw)
			}
			return view, nil
		}, func([]ToolView) { t.Error("summary reached inline registry") })
		const source = `local src={driver={"pi"},tool="update_plan",when={status="done"},card={blocks={{kind="text",text="test"}}}}
			m.summary.register("plan",{title="Plan",source=src})
			src.tool="changed"
			m.command("ping",function() end)
			m.command("late",function() m.summary.register("late",{title="Late",source=src}) end)`
		reload := func(code string) error {
			write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m) `+code+` end}`)
			return m.Reload([]string{"demo"})
		}
		require.NoError(t, reload(source))
		run(t, m, "demo.ping", "", Result{})
		_, err := m.Run(t.Context(), "demo.late", "")
		require.That(t, err != nil)
		synctest.Wait()
		require.That(t, changes.Load() == 0 && calls == 1)
		require.That(t, slices.Equal(m.Widgets(), []Widget{{Kind: "summary", ID: "demo.plan", Title: "Plan"}}), m.Widgets())
		for _, bad := range []string{
			`m.summary.register("bad",{title="Bad",source={tool="bad"}})`,
			`m.summary.register("bad",{title="Bad",source={tool=type}})`,
			source + `; m.summary.register("plan",{title="Other",render=type})`,
		} {
			err := reload(bad)
			require.That(t, errors.Is(err, errOnLoad) && !strings.Contains(err.Error(), "private"), err)
		}
		require.That(t, calls == 3, calls)
		got, err := m.Summaries(t.Context(), "one", nil)
		require.NoError(t, err)
		require.That(t, len(got) == 1 && got[0].Source == view && got[0].Card == (Card{ID: "demo.plan", Title: "Plan"}), got)
		write(t, dir, "config.json", `{"demo":{"toolViews":false}}`)
		require.NoError(t, reload(source+`; m.summary.register("ok",{title="OK",render=function() return {{kind="text",text="ok"}} end})`))
		got, err = m.Summaries(t.Context(), "one", json.RawMessage(`{}`))
		require.NoError(t, err)
		require.That(t, calls == 3 && len(got) == 1 && got[0].Source == nil && got[0].Text == "ok", calls, got)
		require.That(t, slices.Equal(m.Widgets(), []Widget{{Kind: "summary", ID: "demo.ok", Title: "OK"}}), m.Widgets())
	})
}

func TestSummarySourceToolViews(t *testing.T) {
	m, dir := newTestManager(t)
	var published []ToolView
	m.SetToolViewHost(func(_, kind string, _ []byte) (ToolView, error) {
		return &testToolView{kind: kind, Name: "update_plan"}, nil
	}, func(views []ToolView) { published = views })
	reload := func(extra string) []string {
		t.Helper()
		write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m)
			local src={tool="update_plan"}
			m.summary.register("plan",{title="Plan",source=src})
			m.summary.register("copy",{title="Copy",source=src})
			`+extra+` end}`)
		require.NoError(t, m.Reload([]string{"demo"}))
		list, err := m.List([]string{"demo"})
		require.NoError(t, err)
		require.That(t, len(list) == 1 && list[0].Active, list)
		return list[0].ToolViews
	}
	want := []string{"pi:update_plan"}
	keys := reload("")
	require.That(t, slices.Equal(keys, want) && len(published) == 0, keys, published)
	keys = reload(`m.tools.register(src)`)
	require.That(t, slices.Equal(keys, want) && len(published) == 1 && published[0].Kind() == "card", keys, published)
	write(t, dir, "config.json", `{"demo":{"toolViews":false}}`)
	keys = reload("")
	require.That(t, len(keys) == 0 && len(published) == 0, keys, published)
}

func TestSummaryReload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Pause a normal publication after unlocking to queue a summary read
		// and replace its source-only contributor before the last VM responds.
		dir := t.TempDir()
		gate := make(chan struct{})
		var pause atomic.Bool
		m := New(dir, func() {
			if pause.Load() {
				<-gate
			}
		})
		defer m.Close()
		defer func() {
			if pause.Load() {
				close(gate)
			}
		}()
		m.SetToolViewHost(func(_, kind string, _ []byte) (ToolView, error) { return &testToolView{kind: kind}, nil }, nil)
		write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m)
			local value="before"
			m.command("change",function() value="after" end)
			m.dashboard.register("a",{title="A",render=function() return {{kind="text",text=value}} end})
			m.summary.register("b",{title="B",render=function() return {{kind="text",text=value}} end})
		end}`)
		write(t, dir, "src.lua", `return {id="src",description="Test",onLoad=function(m)
			m.summary.register("plan",{title="Plan",source={tool="update_plan"}})
		end}`)
		require.NoError(t, m.Reload([]string{"demo", "src"}))
		pause.Store(true)
		command := make(chan error, 1)
		go func() { _, err := m.Run(t.Context(), "demo.change", ""); command <- err }()
		synctest.Wait()
		result := make(chan error, 1)
		go func() { _, err := m.Summaries(t.Context(), "one", json.RawMessage(`{}`)); result <- err }()
		synctest.Wait()
		require.NoError(t, m.ReloadOne("src"))
		pause.Store(false)
		close(gate)
		require.NoError(t, <-command)
		err := <-result
		require.That(t, errors.Is(err, errClosed), err)
		got, err := m.Summaries(t.Context(), "one", json.RawMessage(`{}`))
		require.NoError(t, err)
		require.That(t, len(got) == 2 && got[0].Text == "after" && got[1].Source != nil, got)
	})
}

func TestSummaryTotalBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, dir := newTestManager(t)
		ids := []string{"c", "b", "a"}
		for _, id := range ids {
			write(t, dir, id+".lua", `return {id="`+id+`",description="Test",onLoad=function(m)
				local s="x"; for i=1,11 do s=s..s end
				local function render()
					local blocks={}
					for i=1,5 do blocks[i]={kind="text",text=s} end
					return blocks
				end
				for i=8,1,-1 do m.summary.register("r"..i,{title="Result",render=render}) end
			end}`)
		}
		require.NoError(t, m.Reload(ids))
		got, err := m.Summaries(t.Context(), "one", json.RawMessage(`{}`))
		require.NoError(t, err)
		// Each card carries a little over 20 KiB with its fallback.
		require.That(t, len(got) == 12 && got[0].ID == "a.r1" && got[11].ID == "b.r4", len(got))
	})
}

func TestSummaryCancelOnGenerationChange(t *testing.T) {
	for _, action := range []string{"reload", "close"} {
		t.Run(action, func(t *testing.T) {
			dir := t.TempDir()
			entered := make(chan struct{})
			gate := make(chan struct{})
			var pause atomic.Bool
			var released atomic.Bool
			release := func() {
				if released.CompareAndSwap(false, true) {
					close(gate)
				}
			}
			m := New(dir, func() {
				if pause.Load() {
					close(entered)
					<-gate
				}
			})
			defer func() {
				release()
				m.Close()
				m.Close() // second Close must stay safe
			}()
			write(t, dir, "busy.lua", `return {id="busy",description="Test",onLoad=function(m)
				local value="before"
				m.on("turn.completed",function() value="after" end)
				m.dashboard.register("a",{title="A",render=function() return {{kind="text",text=value}} end})
				m.summary.register("b",{title="B",render=function() return {{kind="text",text=value}} end})
			end}`)
			write(t, dir, "other.lua", `return {id="other",description="Test"}`)
			require.NoError(t, m.Reload([]string{"busy", "other"}))

			m.mu.RLock()
			busyInst := m.active["busy"]
			m.mu.RUnlock()
			require.That(t, busyInst != nil)

			pause.Store(true)
			m.emit("turn.completed", nil, nil)
			<-entered // busy worker is now blocked inside m.changed
			pause.Store(false)

			errCh := make(chan error, 1)
			go func() {
				_, err := m.Summaries(t.Context(), "s1", json.RawMessage(`{}`))
				errCh <- err
			}()

			// Wait until Summaries has queued its job onto the blocked worker.
			deadline := time.Now().Add(time.Second)
			for len(busyInst.jobs) == 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			require.That(t, len(busyInst.jobs) > 0, "summary job was not queued")

			start := time.Now()
			var closeDone chan struct{}
			if action == "reload" {
				require.NoError(t, m.ReloadOne("other"))
			} else {
				closeDone = make(chan struct{})
				go func() {
					m.Close()
					close(closeDone)
				}()
			}

			err := <-errCh
			elapsed := time.Since(start)
			require.Thatf(t, errors.Is(err, errClosed), "want errClosed, got %v", err)
			require.Thatf(t, elapsed < 50*time.Millisecond, "Summaries stalled %v on %s", elapsed, action)

			release()
			if closeDone != nil {
				<-closeDone
			}
		})
	}
}
