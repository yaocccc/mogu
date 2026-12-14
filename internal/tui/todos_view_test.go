package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func todosView(key, renderer string, data string) proto.ExtensionView {
	return proto.ExtensionView{Key: key, Renderer: renderer, Revision: 1, Data: json.RawMessage(data)}
}

func TestTodosFromExtensionsValidation(t *testing.T) {
	good := `{"steps":[{"id":"a","goal":"first","status":"completed"},{"id":"b","goal":"second","status":"in_progress"}]}`
	bad := []string{
		`null`, `{}`, `[]`, `{"steps":null}`, `{"steps":"x"}`, `not json`,
		`{"steps":[{"id":"","goal":"g","status":"pending"}]}`,
		`{"steps":[{"id":"a","goal":"","status":"pending"}]}`,
		`{"steps":[{"id":"a","goal":"g","status":"done"}]}`,
		`{"steps":[{"id":"a","goal":"g","status":"pending"},{"id":"a","goal":"h","status":"pending"}]}`,
		`{"steps":[{"id":"a","goal":"` + strings.Repeat("x", maxTodosData) + `","status":"pending"}]}`,
	}
	for _, data := range bad {
		_, ok := todosFromExtensions([]proto.ExtensionView{todosView("k", "todos", data)})
		require.That(t, !ok, data)
	}
	// Unknown renderers are skipped whatever their data; the key is opaque.
	steps, ok := todosFromExtensions([]proto.ExtensionView{
		todosView("solpi.plan", "custom", good),
		todosView("x", "todos", `{"steps":[{"id":"","goal":"g","status":"pending"}]}`),
		todosView("any.key", "todos", good),
		todosView("later", "todos", `{"steps":[]}`),
	})
	require.That(t, ok && len(steps) == 2 && steps[1].Goal == "second", steps)
	steps, ok = todosFromExtensions([]proto.ExtensionView{todosView("k", "todos", `{"steps":[]}`)})
	require.That(t, ok && len(steps) == 0, "an empty todos view is valid and clears")
}

// A generic todos view shows without any legacy plugin placement; it wins
// over meta.Plan, clears on empty steps or removal, and an unrelated
// renderer falls back to the legacy gate.
func TestGenericTodosViewNeedsNoPlacement(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	m.cur.todosExpanded = true
	m.setInfo(proto.DaemonInfo{}) // no plugins feature, no placement
	set := func(views ...proto.ExtensionView) {
		t.Helper()
		patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
			meta.Plan = []view.PlanStep{{ID: "old", Goal: "legacy goal", Status: "pending"}}
			meta.Extensions = views
		})
	}
	set(todosView("demo.plan", "todos", `{"steps":[{"id":"1","goal":"done step","status":"completed"},{"id":"2","goal":"running step","status":"in_progress"}]}`))
	mustContain(t, m, "TODOS 2/2", "✓ 1. done step", "○ 2. running step")
	mustNotContain(t, m, "legacy goal")
	require.That(t, m.lay.plan.active)

	// A replaced meta is decoded again: the cache never serves stale steps.
	gen := tb.planGen
	set(todosView("demo.plan", "todos", `{"steps":[{"id":"1","goal":"done step","status":"completed"},{"id":"2","goal":"next goal","status":"in_progress"}]}`))
	mustContain(t, m, "○ 2. next goal")
	require.That(t, tb.planGen == gen+1)

	set(todosView("demo.plan", "todos", `{"steps":[]}`))
	mustNotContain(t, m, "TODOS", "next goal", "legacy goal")
	require.That(t, !m.lay.plan.active)

	// Removal or an unrelated renderer: the legacy plan needs its gate.
	set(todosView("demo.plan", "progress", `{"steps":[{"id":"1","goal":"other renderer","status":"pending"}]}`))
	mustNotContain(t, m, "TODOS", "other renderer", "legacy goal")
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "floating"})
	mustContain(t, m, "legacy goal")
	set()
	mustContain(t, m, "legacy goal")
	noRequest(t, d)
}

// The completed-plan expiry and its timer work for the generic source too.
func TestGenericTodosViewExpiry(t *testing.T) {
	m, tb := inspectorFixture(t, 88, 28, true, view.Item{ID: "x", Role: "assistant", Text: "hello"})
	done := `{"steps":[{"id":"1","goal":"only","status":"completed"}]}`
	tb.snapshot.Meta.Extensions = []proto.ExtensionView{todosView("k", "todos", done)}
	require.That(t, tb.syncPlan() != nil)
	gen := tb.planGen
	mustContain(t, m, "1/1")
	// A fresh meta with the same steps keeps the running timer.
	tb.snapshot.Meta.Extensions = []proto.ExtensionView{todosView("k", "todos", done)}
	require.That(t, tb.syncPlan() == nil && tb.planGen == gen)
	m.update(planExpired{tb.id, gen})
	mustNotContain(t, m, "TODOS", "1/1")
	require.That(t, !m.lay.plan.active)
	tb.snapshot.Meta.Extensions = []proto.ExtensionView{todosView("k", "todos", `{"steps":[{"id":"1","goal":"only","status":"completed"},{"id":"2","goal":"new step","status":"in_progress"}]}`)}
	require.That(t, tb.syncPlan() == nil && tb.planGen == gen+1)
	mustContain(t, m, "TODOS 2/2")
}
