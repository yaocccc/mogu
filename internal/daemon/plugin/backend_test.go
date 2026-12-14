package plugin

import (
	"errors"
	"slices"
	"strings"
	"testing"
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
	if err := m.Reload([]string{"z", "a"}); err != nil {
		t.Fatal(err)
	}
	check := func(n int, want []BackendSubscription) {
		t.Helper()
		if got := m.BackendSubscriptions(); changes != n || !slices.Equal(got, want) {
			t.Fatalf("changes=%d, subscriptions=%+v, want %d %+v", changes, got, n, want)
		}
	}
	z := []BackendSubscription{{"pi", "shared", "other"}}
	for _, k := range []string{"z1", "z2", "z3", "z4", "z5", "z6", "z7"} {
		z = append(z, BackendSubscription{"pi", k, "custom"})
	}
	both := append([]BackendSubscription{{"pi", "shared", "selected"}, {"pi", "A._-0", "selected"}}, z[1:7]...)
	check(1, both)
	m.BackendSubscriptions()[0].Key = "clobbered"
	if _, err := m.Run(t.Context(), "a.late", ""); err == nil {
		t.Fatal("registered a subscription after setup")
	}
	if err := m.SetEnabled("a", false, func() error { return errors.New("commit failed") }); err == nil {
		t.Fatal("disabled despite failed commit")
	}
	check(1, both)
	if err := m.SetEnabled("a", false, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	check(2, z)
	if err := m.SetEnabled("a", true, func() error { return errors.New("commit failed") }); err == nil {
		t.Fatal("enabled despite failed commit")
	}
	check(2, z)
	if err := m.Reload([]string{"z"}); err != nil {
		t.Fatal(err)
	}
	check(2, z)
	if err := m.Reload(nil); err != nil {
		t.Fatal(err)
	}
	check(3, nil)
}

func TestBackendSubscriptionValidationAndRollback(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	reload := func(code string) error {
		write(t, dir, "demo.lua", `return {id="demo",setup=function(m) local add=m.backend.subscribe; `+code+` end}`)
		return m.Reload([]string{"demo"})
	}
	key := strings.Repeat("A", 64)
	if err := reload(`add({driver="pi",key="` + key + `",renderer="View.custom_1"})`); err != nil {
		t.Fatal(err)
	}
	want := []BackendSubscription{{"pi", key, "View.custom_1"}}
	for _, code := range []string{
		`add()`, `add(42)`, `add({})`, `add({driver="pi",key="k"})`,
		`add({driver="pi",key="k",renderer="r"}, function() end)`,
		`add({driver="codex",key="k",renderer="r"})`,
		`add({driver="pi",key="k",renderer="r",method="secret"})`,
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
		if err := reload(code); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("bad setup %s: %v", code, err)
		}
		if got := m.BackendSubscriptions(); !slices.Equal(got, want) {
			t.Fatalf("failed replacement changed subscriptions: %+v", got)
		}
	}
}
