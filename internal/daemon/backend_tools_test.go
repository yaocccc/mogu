//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func toolPeers(t *testing.T, cwd string, instances ...driver.Instance) (*wire, *wire, func()) {
	t.Helper()
	f, srv := fixture{}.listen(t, routeWireConfig(t, cwd, instances...))
	a, b := f.connect(t), f.connect(t)
	return a, b, func() {
		a.c.CloseNow()
		b.c.CloseNow()
		srv.Close()
		f.s.Close()
	}
}

func toolChange(id, name string, disabled bool) proto.BackendSetToolDisabledParams {
	return proto.BackendSetToolDisabledParams{InstanceID: id, Tool: name, Disabled: disabled}
}

func toolPrefs(t *testing.T, row proto.BackendToolSettings, pending bool) proto.BackendToolPreferences {
	t.Helper()
	require.That(t, (row.Pending != nil) == pending, row)
	if !pending {
		return row.BackendToolPreferences
	}
	// A v16 client unaware of pending exclusions must see the read-only shape.
	require.That(t, !row.CustomNames && row.Tools != nil && len(row.Tools) == 0 &&
		row.DisabledTools != nil && len(row.DisabledTools) == 0, row)
	return *row.Pending
}

func TestBackendToolsWire(t *testing.T) {
	cwd := t.TempDir()
	one := driver.Instance{ID: "one", Kind: "pi", Health: driver.Unavailable}
	two := driver.Instance{ID: "two", Kind: "codex", Label: "Other", Health: driver.Unavailable}
	unknown := driver.Instance{ID: "three", Kind: "fake", Health: driver.Unavailable}
	pending := driver.Instance{ID: "work", Kind: "agy", Label: "Antigravity CLI", Health: driver.Unavailable}
	a, b, stop := toolPeers(t, cwd, one, two, unknown, pending)
	defer stop()
	got := callResult[proto.BackendTools](a, proto.MethodBackendTools, nil)
	require.That(t, len(got.Instances) == 3, got)
	for n, want := range []driver.Instance{one, two, pending} {
		row := got.Instances[n]
		factory, _ := backend.Lookup(want.Kind)
		prefs := toolPrefs(t, row, want.ID == pending.ID)
		require.That(t, row.InstanceID == want.ID && prefs.CustomNames == factory.CustomNames && prefs.Tools != nil &&
			slices.Equal(prefs.Tools, factory.Tools) && prefs.DisabledTools != nil && len(prefs.DisabledTools) == 0, row)
	}
	require.That(t, got.Instances[0].Label == "one" && got.Instances[1].Label == "Other", got)
	require.That(t, got.Instances[2].Label == pending.Label, got)
	const set = proto.MethodBackendSetToolDisabled
	for _, bad := range []any{
		toolChange(pending.ID, "bad name", true), toolChange(pending.ID, "*", false),
		map[string]any{"instanceId": "one", "tool": "read"},
		map[string]any{"tool": "read", "disabled": true},
		map[string]any{"instanceId": "one", "disabled": true},
		map[string]any{"instanceId": "one", "tool": "read", "disabled": "true"},
		map[string]any{"instanceId": "one", "tool": "read", "disabled": nil},
		json.RawMessage(`{"instanceId":"one","tool":"read","disabled":true,"disabled":false}`),
		toolChange("", "read", true), toolChange("three", "read", true), toolChange("missing", "read", true), toolChange("two", "not.native", true),
	} {
		a.fails(proto.CodeBadRequest, set, bad)
	}
	for _, name := range []string{"", "-arg", ".dot", " tool", "tool ", "é", "a/b", "a\nb", strings.Repeat("a", 129)} {
		a.fails(proto.CodeBadRequest, set, toolChange("one", name, true))
	}
	name := "_a.0:-" + strings.Repeat("Z", 122)
	change := toolChange("one", name, true)
	for range 2 {
		got = callResult[proto.BackendTools](a, set, change)
		require.That(t, slices.Equal(got.Instances[0].DisabledTools, []string{name}) && len(got.Instances[1].DisabledTools) == 0, got)
		require.That(t, len(got.Instances) == 3 && got.Instances[2].InstanceID == pending.ID && len(toolPrefs(t, got.Instances[2], true).DisabledTools) == 0, got)
	}
	for _, w := range []*wire{a, b} {
		w.call(proto.MethodBackendTools, nil, nil) // drain through a reply after both writes
		var count int
		for _, e := range w.events {
			if e.Event == proto.EventBackendToolsChanged {
				require.That(t, string(e.Data) == "{}", e)
				count++
			}
		}
		require.That(t, count == 1, count)
	}
	change.Disabled = false
	got = callResult[proto.BackendTools](b, set, change)
	require.That(t, got.Instances[0].DisabledTools != nil && len(got.Instances[0].DisabledTools) == 0, got)
}

func hookInstance(t *testing.T, dir, id string) driver.Instance {
	t.Helper()
	factory, ok := backend.Lookup("agy")
	require.That(t, ok)
	r, err := factory.Configure(backend.Options{Root: filepath.Join(dir, id), Bin: "/bin/false"})
	require.NoError(t, err)
	require.That(t, r.Driver != nil, r.Reason)
	return driver.Instance{ID: id, Kind: factory.Kind, Driver: r.Driver, Health: r.Health}
}

func TestBackendToolsHookOptIn(t *testing.T) {
	cwd := t.TempDir()
	template, err := os.ReadFile("backend/agy/hooks.json")
	require.NoError(t, err)
	work := filepath.Join(cwd, "work")
	path := filepath.Join(work, "config", "hooks.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	want := []string{"read_file", "write_file", "edit_file", "run_command", "manage_task", "search_web", "ask_question"}
	var saved []string
	restart := func(pending bool, change proto.BackendSetToolDisabledParams, after ...string) {
		t.Helper()
		a, _, stop := toolPeers(t, cwd, hookInstance(t, work, "work"), hookInstance(t, cwd, "other"))
		defer stop()
		got := callResult[proto.BackendTools](a, proto.MethodBackendTools, nil)
		require.That(t, len(got.Instances) == 2, got)
		row, other := toolPrefs(t, got.Instances[0], pending), toolPrefs(t, got.Instances[1], true)
		require.That(t, other.CustomNames && slices.Equal(other.Tools, want) && len(other.DisabledTools) == 0, other)
		require.That(t, row.CustomNames && slices.Equal(row.Tools, want) && slices.Equal(row.DisabledTools, saved), row)
		got = callResult[proto.BackendTools](a, proto.MethodBackendSetToolDisabled, change)
		require.That(t, slices.Equal(toolPrefs(t, got.Instances[0], pending).DisabledTools, after) &&
			len(toolPrefs(t, got.Instances[1], true).DisabledTools) == 0, got)
		saved = after
	}
	require.NoError(t, os.WriteFile(path, template, 0600))
	restart(false, toolChange("work", "read_file", true), "read_file")
	require.NoError(t, os.Remove(path))
	restart(true, toolChange("work", "plugin.Run:extra", true), "plugin.Run:extra", "read_file")
	require.NoError(t, os.WriteFile(path, template, 0600))
	restart(false, toolChange("work", "plugin.Run:extra", false), "read_file")
}

func TestBackendToolsManageHook(t *testing.T) {
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	shared := filepath.Join(cwd, "shared")
	a, b, stop := toolPeers(t, cwd, hookInstance(t, shared, "work"), hookInstance(t, shared, "second"),
		hookInstance(t, cwd, "other"), driver.Instance{ID: "plain", Kind: "pi"})
	defer stop()
	const set = proto.MethodBackendSetToolHook
	path := filepath.Join(shared, "config", "hooks.json")
	install := proto.BackendSetToolHookParams{InstanceID: "work", Action: "install", ConfirmPath: path}
	got := callResult[proto.BackendTools](a, proto.MethodBackendSetToolDisabled, toolChange("work", "plugin.Run", true))
	row := got.Instances[0]
	require.That(t, slices.Equal(toolPrefs(t, row, true).DisabledTools, []string{"plugin.Run"}), row)
	require.That(t, row.Hook != nil && *row.Hook == (proto.BackendToolHook{Path: path}), row)
	require.That(t, got.Instances[3].Hook == nil, got)
	for _, bad := range []any{
		map[string]any{"instanceId": "work", "action": "install"},
		map[string]any{"instanceId": "work", "action": "install", "confirmPath": path, "command": "ignored"},
		proto.BackendSetToolHookParams{InstanceID: "work", Action: "toggle", ConfirmPath: path},
		proto.BackendSetToolHookParams{InstanceID: "other", Action: "install", ConfirmPath: path},
		proto.BackendSetToolHookParams{InstanceID: "plain", Action: "install", ConfirmPath: path},
	} {
		a.fails(proto.CodeBadRequest, set, bad)
	}
	_, err = os.Stat(filepath.Dir(path))
	require.That(t, os.IsNotExist(err), err)
	b.call(proto.MethodBackendTools, nil, nil)
	b.events = nil
	for range 2 {
		got = callResult[proto.BackendTools](a, set, install)
		for _, item := range got.Instances[:2] {
			require.That(t, item.Pending == nil && item.Hook.Installed && item.Hook.Problem == "", item)
		}
		require.That(t, got.Instances[2].Pending != nil && !got.Instances[2].Hook.Installed, got)
		require.That(t, slices.Equal(got.Instances[0].DisabledTools, []string{"plugin.Run"}) && len(got.Instances[1].DisabledTools) == 0, got)
	}
	b.call(proto.MethodBackendTools, nil, nil)
	require.That(t, len(decodedWireEvents[struct{}](t, b.events, proto.EventBackendToolsChanged)) == 1, b.events)
	remove := install
	remove.Action = "uninstall"
	got = callResult[proto.BackendTools](b, set, remove)
	row = got.Instances[0]
	require.That(t, !row.Hook.Installed && slices.Equal(toolPrefs(t, row, true).DisabledTools, []string{"plugin.Run"}), row)
	require.That(t, got.Instances[1].Pending != nil, got)
}

func TestBackendToolsPersistence(t *testing.T) {
	cwd := t.TempDir()
	one := driver.Instance{ID: "one", Kind: "pi", Health: driver.Unavailable}
	two := driver.Instance{ID: "two", Kind: "pi", Health: driver.Unavailable}
	const set = proto.MethodBackendSetToolDisabled
	t.Run("concurrent", func(t *testing.T) {
		a, b, stop := toolPeers(t, cwd, one, two)
		defer stop()
		x := a.send(set, toolChange("one", "read", true))
		y := b.send(set, toolChange("one", "Read", true))
		a.mustWait(x, nil)
		b.mustWait(y, nil)
		a.call(set, toolChange("two", "other", true), nil)
	})
	t.Run("reused ID", func(t *testing.T) {
		replacement := one
		replacement.Kind = "codex"
		a, _, stop := toolPeers(t, cwd, replacement)
		defer stop()
		got := callResult[proto.BackendTools](a, proto.MethodBackendTools, nil)
		require.That(t, len(got.Instances) == 1 && len(got.Instances[0].DisabledTools) == 0, got)
		a.call(set, toolChange("one", got.Instances[0].Tools[0], true), nil)
	})
	a, _, stop := toolPeers(t, cwd, one, two)
	defer stop()
	got := callResult[proto.BackendTools](a, proto.MethodBackendTools, nil)
	require.That(t, slices.Equal(got.Instances[0].DisabledTools, []string{"Read", "read"}) && slices.Equal(got.Instances[1].DisabledTools, []string{"other"}), got)
	for i := 2; i < 128; i++ {
		a.call(set, toolChange("one", fmt.Sprintf("a%d", i), true), nil)
	}
	a.call(set, toolChange("one", "read", true), nil)
	a.fails(proto.CodeBadRequest, set, toolChange("one", "overflow", true))
	a.call(set, toolChange("one", "read", false), nil)
	a.call(set, toolChange("one", "overflow", true), nil)
	path := filepath.Join(cwd, "state", "backend-tools.json")
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.That(t, info.Mode().Perm() == 0600, info.Mode())
}

func TestBackendToolsEmptyAndCorrupt(t *testing.T) {
	cwd := t.TempDir()
	a, _, stop := toolPeers(t, cwd)
	defer stop()
	got := callResult[proto.BackendTools](a, proto.MethodBackendTools, nil)
	require.That(t, got.Instances != nil && len(got.Instances) == 0, got)
	path := filepath.Join(cwd, "state", "backend-tools.json")
	for _, raw := range []string{
		"{", "null", `{"unexpected":"private"}`, strings.Repeat(" ", 1<<20) + `{"instances":[]}`,
		`{"instances":[{"instanceId":"a","kind":"pi","disabledTools":["bad name"]}]}`,
		`{"instances":[{"instanceId":"a","kind":"pi","disabledTools":["read","read"]}]}`,
		`{"instances":[{"instanceId":"a","kind":"codex","disabledTools":["not.native"]}]}`,
	} {
		require.NoError(t, os.WriteFile(path, []byte(raw), 0600))
		e := a.wait(a.send(proto.MethodBackendTools, nil), nil)
		require.That(t, e != nil && e.Code == proto.CodeUnavailable && !strings.Contains(e.Message, "private"), e)
	}
}

type toolWriter struct {
	*drivertest.Fake
	opened chan driver.OpenRequest
}

func (f *toolWriter) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	f.opened <- req
	return f.Fake.Open(ctx, req)
}

func TestBackendToolsWriterSnapshots(t *testing.T) {
	cwd := t.TempDir()
	factory, _ := backend.Lookup("codex")
	before, after := factory.Tools[0], factory.Tools[1]
	fake := &toolWriter{drivertest.New(drivertest.Config{Kind: factory.Kind, Namespace: "store", Models: []driver.Model{{Provider: "p", ID: "model"}}}), make(chan driver.OpenRequest, 3)}
	a, _, stop := toolPeers(t, cwd, driver.Instance{ID: "one", Kind: factory.Kind, Driver: fake, Health: driver.Ready})
	defer stop()
	preview := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	create := proto.SessionNewParams{Cwd: cwd, RouteID: preview.Routes[0].RouteID}
	path := filepath.Join(cwd, "state", "backend-tools.json")
	require.NoError(t, os.WriteFile(path, []byte("null"), 0600))
	change := toolChange("one", before, true)
	a.fails(proto.CodeUnavailable, proto.MethodBackendSetToolDisabled, change)
	a.fails(proto.CodeUnavailable, proto.MethodSessionNew, create)
	require.That(t, len(fake.opened) == 0, "opened without known settings")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, string(data) == "null", string(data))
	require.NoError(t, os.Remove(path))
	a.call(proto.MethodBackendSetToolDisabled, change, nil)
	info := callResult[proto.SessionOpened](a, proto.MethodSessionNew, create).Session
	require.That(t, len(fake.opened) == 1, fake.Counts())
	first := <-fake.opened
	a.call(proto.MethodBackendSetToolDisabled, toolChange("one", after, true), nil)
	a.call(proto.MethodBackendSetToolDisabled, toolChange("one", before, false), nil)
	require.That(t, first.Resume == nil && slices.Equal(first.DisabledTools, []string{before}) && fake.Counts().Writers == 1 && fake.Counts().Opened == 1, first.DisabledTools, fake.Counts())
	a.snapshot(info.Session)
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: info.Session}, nil)
	a.call(proto.MethodSessionSubmit, proto.SubmitParams{Session: info.Session, OperationID: "resume", Text: "resume", RouteID: create.RouteID}, nil)
	require.That(t, len(fake.opened) == 1, fake.Counts())
	resumed := <-fake.opened
	require.That(t, resumed.Resume != nil && slices.Equal(resumed.DisabledTools, []string{after}), resumed.DisabledTools)
}
