package plugin

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

type testToolView struct {
	Name string
	RPC  string
	Data []any
}

func (v *testToolView) Keys() []string        { return []string{"pi:" + v.Name} }
func (v *testToolView) SubsessionRPC() string { return v.RPC }

func TestToolViewRegistration(t *testing.T) {
	m, dir := newTestManager(t)
	reload := func(code string) error {
		write(t, dir, "demo.lua", `return {id="demo",setup=function(m) local add=m.tools.view; `+code+` end}`)
		return m.Reload([]string{"demo"})
	}
	require.That(t, reload(`add({name="x"})`) != nil, "accepted declaration without a validator")
	var published []ToolView
	calls, publications := 0, 0
	m.SetToolViewHost(func(id string, raw []byte) (ToolView, error) {
		calls++
		var v testToolView
		if id != "demo" || json.Unmarshal(raw, &v) != nil || v.Name == "" {
			return nil, errors.New("private validator error")
		}
		return &v, nil
	}, func(views []ToolView) {
		publications++
		published = views
	})
	require.NoError(t, reload(`local t={name="good", data={true,3,"text"}}; add(t); t.name="other"; t.data[1]=false
		m.command("late", function() add({name="late"}) end)`))
	require.That(t, len(published) == 1)
	v := published[0].(*testToolView)
	require.That(t, v.Name == "good" && slices.Equal(v.Data, []any{true, 3.0, "text"}), v)
	_, err := m.Run(t.Context(), "demo.late", "")
	require.That(t, err != nil && calls == 1, "registration escaped setup")
	for _, bad := range []string{
		`add()`, `add(1)`, `add({name="a"},1)`, `add({name="a",bad=function() end})`,
		`add({name="a",bad={[2]=true}})`, `add({name="a",bad={1,k=2}})`,
		`add({name="a",bad=0/0})`, `local t={name="a"}; t.self=t; add(t)`,
		`local a={}; for i=1,22 do a={a,a} end; add({name="a",bad=a})`,
	} {
		require.Thatf(t, reload(bad) != nil && calls == 1, "invalid graph reached host: %s", bad)
	}
	for _, bad := range []string{
		`add({name="a"}); add({name="a"})`, `add({name="a"}); add({})`,
		`for i=1,17 do add({name="item"..i}) end`,
	} {
		err := reload(bad)
		require.Thatf(t, err != nil && !strings.Contains(err.Error(), "private"), "setup %s: %v", bad, err)
	}
	require.That(t, publications == 1 && published[0] == v, "published a failed replacement")
	require.NoError(t, reload(`for i=1,16 do add({name="item"..i}) end`))
	require.That(t, publications == 2 && len(published) == 16)
	err = m.SetEnabled("demo", false, func() error { return errors.New("commit failed") })
	require.That(t, err != nil && publications == 2, "published before commit")
	require.NoError(t, m.Reload(nil))
	require.That(t, publications == 3 && len(published) == 0)
}

func TestToolViewConfigSwitchAndRPCs(t *testing.T) {
	m, dir := newTestManager(t)
	var published []ToolView
	m.SetToolViewHost(func(_ string, raw []byte) (ToolView, error) {
		var v testToolView
		return &v, json.Unmarshal(raw, &v)
	}, func(views []ToolView) { published = views })
	write(t, dir, "demo.lua", `return {id="demo",setup=function(m)
		m.tools.view({name="a", rpc="worker.transcript"})
		m.tools.view({name="b", rpc="worker.transcript"})
		m.tools.view({name="c", rpc="other.transcript"})
		m.tools.view({name="d"})
		m.command("ping", function() return "pong" end)
	end}`)
	info := func() Info {
		t.Helper()
		list, err := m.List([]string{"demo"})
		require.NoError(t, err)
		require.That(t, len(list) == 1 && list[0].Active, list)
		return list[0]
	}
	require.NoError(t, m.Reload([]string{"demo"}))
	got := info()
	require.That(t, len(published) == 4 && len(got.ToolViews) == 4 &&
		slices.Equal(got.ToolViewRPCs, []string{"worker.transcript", "other.transcript"}), got)

	// Only the views switch off; other registrations keep working after reload.
	write(t, dir, "config.json", `{"demo":{"toolViews":false}}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	got = info()
	require.That(t, len(published) == 0 && len(got.ToolViews) == 0 && len(got.ToolViewRPCs) == 0 && got.LoadError == "", got)
	_, err := m.Run(t.Context(), "demo.ping", "")
	require.NoError(t, err)

	write(t, dir, "config.json", `{"demo":{"toolViews":true}}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	require.That(t, len(published) == 4 && len(info().ToolViewRPCs) == 2, published)
}
