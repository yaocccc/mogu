package plugin

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestBackendSubscriptions(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "z.lua", `return {id="z",setup=function(m)
		m.backend.subscribe({driver="pi",key="shared",renderer="other"})
		for i=1,7 do m.backend.subscribe({driver="pi",key="z"..i,renderer="custom"}) end
	end}`)
	write(t, dir, "a.lua", `return {id="a",setup=function(m)
		local sub = {driver="pi",key="shared",renderer="selected"}
		m.backend.subscribe(sub)
		sub.key = "A._-0"
		m.backend.subscribe(sub)
		m.command("late",function() m.backend.subscribe({driver="pi",key="late",renderer="other"}) end)
	end}`)
	changes := 0
	var m *Manager
	m = New(dir, func() { m.BackendSubscriptions(); changes++ })
	defer m.Close()
	require.NoError(t, m.Reload([]string{"z", "a"}))
	check := func(n int, want []BackendSubscription) {
		t.Helper()
		got := m.BackendSubscriptions()
		require.Thatf(t, changes == n && slices.EqualFunc(got, want, BackendSubscription.Equal), "changes=%d, subscriptions=%+v, want %d %+v", changes, got, n, want)
	}
	z := []BackendSubscription{{Driver: "pi", Key: "shared", Renderer: "other"}}
	for _, k := range []string{"z1", "z2", "z3", "z4", "z5", "z6", "z7"} {
		z = append(z, BackendSubscription{Driver: "pi", Key: k, Renderer: "custom"})
	}
	both := append([]BackendSubscription{{Driver: "pi", Key: "shared", Renderer: "selected"}, {Driver: "pi", Key: "A._-0", Renderer: "selected"}}, z[1:7]...)
	check(1, both)
	m.BackendSubscriptions()[0].Key = "clobbered"
	_, err := m.Run(t.Context(), "a.late", "")
	require.That(t, err != nil, "registered a subscription after setup")
	require.That(t, m.SetEnabled("a", false, func() error { return errors.New("commit failed") }) != nil, "disabled despite failed commit")
	check(1, both)
	require.NoError(t, m.SetEnabled("a", false, func() error { return nil }))
	check(2, z)
	require.That(t, m.SetEnabled("a", true, func() error { return errors.New("commit failed") }) != nil, "enabled despite failed commit")
	check(2, z)
	require.NoError(t, m.Reload([]string{"z"}))
	check(2, z)
	require.NoError(t, m.Reload(nil))
	check(3, nil)
}

func TestBackendSubscriptionFieldReload(t *testing.T) {
	dir := t.TempDir()
	changes := 0
	m := New(dir, func() { changes++ })
	defer m.Close()
	reload := func(field string, want int) {
		t.Helper()
		write(t, dir, "demo.lua", `return {id="demo",setup=function(m)
			m.backend.subscribe({driver="pi",key="k",renderer="r",source="tool_result",
				tool="sample",fields={data="details.`+field+`"}})
		end}`)
		require.NoError(t, m.Reload([]string{"demo"}))
		got := m.BackendSubscriptions()
		require.Thatf(t, changes == want && len(got) == 1 && got[0].Fields["data"] == "details."+field, "changes=%d subscriptions=%+v", changes, got)
		got[0].Fields["data"] = "mutated"
	}
	reload("first", 1)
	reload("first", 1)
	reload("second", 2)
}

func TestBackendSubscriptionValidationAndRollback(t *testing.T) {
	m, dir := newTestManager(t)
	reload := func(code string) error {
		write(t, dir, "demo.lua", `return {id="demo",setup=function(m) local add=m.backend.subscribe; `+code+` end}`)
		return m.Reload([]string{"demo"})
	}
	key := strings.Repeat("A", 64)
	require.NoError(t, reload(`add({driver="pi",key="`+key+`",renderer="View.custom_1"})`))
	want := []BackendSubscription{{Driver: "pi", Key: key, Renderer: "View.custom_1"}}
	for _, code := range []string{
		`add()`, `add(42)`, `add({})`, `add({driver="pi",key="k"})`,
		`add({driver="pi",key="k",renderer="r"}, function() end)`,
		`add({driver="codex",key="k",renderer="r"})`,
		`add({driver="pi",key="k",renderer="r",method="secret"})`,
		`add({driver="pi",key="k",renderer="r",source="unknown"})`,
		`add({driver="pi",key="k",renderer="r",tool="x"})`,
		`add({driver="pi",key="k",renderer="r",source="tool_result",tool="x",fields={}})`,
		`add({driver="pi",key="k",renderer="r",source="tool_result",fields={x="details.x"}})`,
		`add({driver="pi",key="k",renderer="r",source="tool_result",tool="x",fields={x="arguments.x"}})`,
		`add({driver="pi",key="k",renderer="r",source="tool_result",tool="x",fields={x="details.*"}})`,
		`add({driver="pi",key="k",renderer="r",source="tool_result",tool="x",fields={x="details.a..x"}})`,
		`local f={};for i=1,9 do f["x"..i]="details.a" end;add({driver="pi",key="k",renderer="r",source="tool_result",tool="x",fields=f})`,
		`add({driver="pi",key="k",renderer="r",true})`,
		`add({driver="pi",key=1,renderer="r"})`,
		`add({driver="pi",key="",renderer="r"})`,
		`add({driver="pi",key="k",renderer=true})`,
		`add({driver="pi",key="k",renderer="1view"})`,
		`add({driver="pi",key="k/secret",renderer="r"})`,
		`add({driver="pi",key="中文",renderer="r"})`,
		`add({driver="pi",key="` + key + `a",renderer="r"})`,
		`add({driver="pi",key="k",renderer="` + key + `a"})`,
		`add({driver="pi",key="k",renderer="r"});add({driver="pi",key="k",renderer="other"})`,
		`for i=1,9 do add({driver="pi",key="k"..i,renderer="r"}) end`,
	} {
		err := reload(code)
		require.Thatf(t, err != nil && !strings.Contains(err.Error(), "secret"), "bad setup %s: %v", code, err)
		got := m.BackendSubscriptions()
		require.Thatf(t, slices.EqualFunc(got, want, BackendSubscription.Equal), "failed replacement changed subscriptions: %+v", got)
	}
}
