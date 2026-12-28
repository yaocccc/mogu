//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDelegateSettingsWire(t *testing.T) {
	cwd := t.TempDir()
	cfg := routeWireConfig(t, cwd, driver.Instance{ID: "worker", Kind: "fake", Health: driver.Ready,
		Driver: drivertest.New(drivertest.Config{Namespace: "worker", Models: []driver.Model{
			{Provider: "p", ID: "m"}, {Provider: "q", ID: "m"},
		}})})
	cfg.Delegates = map[string]daemon.DelegateProfile{"old": {Backend: "worker", Model: "gone", Description: "Old"}}
	path := filepath.Join(cfg.StateDir, proto.DaemonConfigFile)
	writeJSON(t, path, map[string]any{"Delegates": cfg.Delegates, "future": []string{}, "plugins": []string{}})
	f := fixture{}.serve(t, cfg)
	a, b := f.connect(t), f.connect(t)
	const list, update = proto.MethodDelegatesList, proto.MethodDelegatesUpdate
	old := proto.DelegateProfile{Name: "old", Backend: "worker", Model: "gone", Description: "Old"}
	p := proto.DelegateProfile{Name: "check", Backend: "worker", Model: "p/m", Description: "Check"}
	require.That(t, slices.Equal(callResult[proto.DelegateList](a, list, nil).Profiles, []proto.DelegateProfile{old}), "startup profile missing")
	for _, bad := range []any{
		nil, map[string]any{"before": nil, "after": p}, map[string]any{"before": old, "after": nil},
		map[string]any{"after": p, "unknown": true}, map[string]any{"after": p, "cwd": nil},
		map[string]any{"after": p, "cwd": "relative"}, map[string]any{"before": map[string]string{"name": "old"}},
	} {
		a.fails(proto.CodeBadRequest, update, bad)
	}
	for _, field := range []string{"name", "backend", "model", "description"} {
		bad := map[string]string{"name": p.Name, "backend": p.Backend, "model": p.Model, "description": p.Description}
		bad[field] = " "
		a.fails(proto.CodeBadRequest, update, map[string]any{"after": bad})
	}
	bad := p
	bad.Backend = "disabled"
	a.fails(proto.CodeBadRequest, update, proto.DelegatesUpdateParams{After: &bad})
	bad = p
	bad.Thinking = "unsupported"
	a.fails(proto.CodeUnavailable, update, proto.DelegatesUpdateParams{After: &bad})
	for _, model := range []string{"m", "missing"} {
		bad := p
		bad.Model = model
		a.fails(proto.CodeUnavailable, update, proto.DelegatesUpdateParams{After: &bad})
	}
	got := callResult[proto.DelegateList](a, update, proto.DelegatesUpdateParams{After: &p})
	require.That(t, slices.Equal(got.Profiles, []proto.DelegateProfile{p, old}), got)
	rename := p
	rename.Name, rename.Description = "OLD", "Changed"
	a.fails(proto.CodeConflict, update, proto.DelegatesUpdateParams{After: &p})
	a.fails(proto.CodeConflict, update, proto.DelegatesUpdateParams{Before: &p, After: &rename})
	b.call(update, proto.DelegatesUpdateParams{Before: &old}, nil) // removed model need not resolve
	got = callResult[proto.DelegateList](a, update, proto.DelegatesUpdateParams{Before: &p, After: &rename, Cwd: cwd})
	require.That(t, slices.Equal(got.Profiles, []proto.DelegateProfile{rename}), got)
	b.call(update, proto.DelegatesUpdateParams{Before: &rename, After: &rename}, nil) // no change event
	stale := rename
	stale.Description = p.Description
	b.fails(proto.CodeConflict, update, proto.DelegatesUpdateParams{Before: &stale})
	b.fails(proto.CodeConflict, update, proto.DelegatesUpdateParams{Before: &p, After: &rename})
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &fields))
	require.That(t, string(fields["future"]) == "[]" && string(fields["plugins"]) == "[]" && fields["Delegates"] != nil, fields)
	saved, err := daemon.LoadConfig(cfg.StateDir)
	require.NoError(t, err)
	require.That(t, len(saved.Delegates) == 1 && saved.Delegates[rename.Name].Description == rename.Description, saved.Delegates)

	writeJSON(t, path, map[string]any{"delegates": cfg.Delegates})
	a.fails(proto.CodeConflict, update, proto.DelegatesUpdateParams{Before: &rename})
	broken := []byte(`{"delegates":{"PRIVATE_DIAGNOSTIC":{}}}`)
	require.NoError(t, os.WriteFile(path, broken, 0600))
	e := a.wait(a.send(update, proto.DelegatesUpdateParams{Before: &rename}), nil)
	require.That(t, e != nil && !strings.Contains(e.Message, "PRIVATE_DIAGNOSTIC") && !strings.Contains(e.Message, cwd), e)
	for _, w := range []*wire{a, b} {
		got = callResult[proto.DelegateList](w, list, nil)
		require.That(t, slices.Equal(got.Profiles, []proto.DelegateProfile{rename}), got)
		count := 0
		for _, event := range w.events {
			if event.Event == proto.EventDelegatesChanged {
				require.That(t, string(event.Data) == "{}", event)
				count++
			}
		}
		require.That(t, count == 3, count)
	}
}

func TestDelegateSettingsWriterSnapshot(t *testing.T) {
	e := edgeBackendFixture(t)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
	p := proto.DelegateProfile{Name: "review", Backend: "cx", Model: "codex-fixture", Description: "Original"}
	e.w.call(proto.MethodDelegatesUpdate, proto.DelegatesUpdateParams{After: &p}, nil)
	open := func(id string) delegateControl {
		h := e.newEdgeSession(e.pi, id).Session
		e.submit(h, e.pi, id, "/fixture-hold", "accepted")
		pid, _ := e.piCalls(t)
		return delegateControl{e, h, piMCP(t, e.fixture, pid).connect(t)}
	}
	old := open("first")
	got := callResult[proto.DelegateList](e.w, proto.MethodDelegatesUpdate, proto.DelegatesUpdateParams{Before: &p})
	require.That(t, got.Profiles != nil && len(got.Profiles) == 0, got)
	fresh := open("second")
	require.That(t, delegateTools(t, fresh.client)["create_subagent"] == nil, "deleted profile still advertised")
	require.That(t, strings.Contains(stringify(delegateTools(t, old.client)["create_subagent"]), p.Description), "old schema changed")
	op, child, dialog := old.start(t, "Reviewer")
	require.That(t, op.RouteID == e.cx && e.cxCount(t, "turn/start") == 1, op)
	edgeAnswer(e.w, child, dialog)
}
