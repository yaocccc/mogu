package tui

import (
	"encoding/json"
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestResumeIndexedSearch(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		var q proto.SessionsListParams
		_ = json.Unmarshal(f.Params, &q)
		if q.Query != "" {
			// The invisible native ID matched, not the displayed title.
			return proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{{LogicalID: "remote", NativeID: "needle", Name: "Found remotely", Source: "pi"}}}, nil
		}
		return proto.SessionsListResult{Total: 0, TitlesPending: true}, nil
	})
	drain(t, m, m.showResume(true, false, "pi"))
	var q proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &q)
	require.That(t, q.Indexed && q.Limit == 20 && q.Source == "pi" && q.Cwd == "" && q.Cursor == "", q)
	mustNotContain(t, m, "0/0")
	p := m.top()
	p.edit.SetValue("old")
	stale := m.popupChanged(p)
	old := request{version: p.version}
	p.edit.SetValue(" needle ")
	current := m.popupChanged(p)
	drain(t, m, stale)
	drain(t, m, m.resumeReady(old, proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{{Name: "stale"}}}))
	noRequest(t, d)
	mustContain(t, m, m.tr("Searching…", "搜索中…"))
	drain(t, m, current)
	q = proto.SessionsListParams{}
	expect(t, d, proto.MethodSessionsList, &q)
	require.That(t, q.Indexed && q.Source == "pi" && q.Query == "needle" && q.Cursor == "" && q.Limit == 20, q)
	mustContain(t, m, "Found remotely")
	mustNotContain(t, m, "1/1")
	mustNotContain(t, m, "stale")
	noRequest(t, d)
}

func TestResumeIndexedRefreshPreservesPages(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	first := proto.SessionsListResult{Total: 601, Next: "more"}
	for i := range 20 {
		id := fmt.Sprintf("id%d", i)
		first.Sessions = append(first.Sessions, proto.SessionSummary{LogicalID: id, Name: id, Cwd: m.opts.Cwd})
	}
	handler := func(title string, pending bool) handler {
		return func(f proto.Frame) (any, *proto.Error) {
			var q proto.SessionsListParams
			_ = json.Unmarshal(f.Params, &q)
			if q.Cursor == "more" {
				return proto.SessionsListResult{Total: 601, Next: "last", TitlesPending: pending, Sessions: []proto.SessionSummary{{LogicalID: "target", Name: title}}}, nil
			}
			return first, nil
		}
	}
	d.on(proto.MethodSessionsList, handler("before", true))
	drain(t, m, m.history())
	var recent proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &recent)
	require.That(t, recent.Limit == 20 && recent.Indexed && recent.Cwd == m.opts.Cwd, recent)
	drain(t, m, m.openResume(false))
	var q proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &q)
	require.That(t, q.Limit == 20 && q.Indexed && q.Cursor == "", q)
	noRequest(t, d)
	p := m.top()
	// Moving down away from the end loads nothing.
	press(t, m, key(tea.KeyDown))
	noRequest(t, d)
	p.moveTo(m, 16)
	press(t, m, key(tea.KeyDown))
	expect(t, d, proto.MethodSessionsList, &q)
	require.That(t, q.Cursor == "more" && q.Limit == 20 && q.Indexed && p.selected == 17, q, p.selected)
	noRequest(t, d)
	p.moveTo(m, 20)
	mustContain(t, m, "before")
	mustNotContain(t, m, "21/601", "^L")
	d.on(proto.MethodSessionsList, handler("after", false))
	a := event(m, proto.EventSessionsChanged, struct{}{})
	b := event(m, proto.EventSessionsChanged, struct{}{})
	drain(t, m, a)
	noRequest(t, d)
	drain(t, m, b)
	var pages int
	for len(d.requests) > 0 {
		f := req(t, d)
		if f.Method == proto.MethodSessionsList {
			var params proto.SessionsListParams
			require.NoError(t, json.Unmarshal(f.Params, &params))
			if params.Cursor != "" {
				require.That(t, params.Cursor == "more", params)
				pages++
			}
		}
	}
	require.That(t, pages == 1 && len(p.options) == 21 && p.selected == 20 && p.nextPage == "last", pages, p.selected, p.nextPage)
	mustContain(t, m, "after")
}

// Scrolling while a page is in flight neither queues another page nor wraps
// past the last loaded row; the next scroll after the reply continues.
func TestResumeScrollLoadsOnePage(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	page := func(cursor, next string) proto.SessionsListResult {
		v := proto.SessionsListResult{Total: 100, Next: next}
		for i := range 20 {
			id := fmt.Sprintf("%s%d", cursor, i)
			v.Sessions = append(v.Sessions, proto.SessionSummary{LogicalID: id, Name: id})
		}
		return v
	}
	drain(t, m, m.openResume(false))
	expect(t, d, proto.MethodSessionsList, nil)
	p := m.top()
	p.version = m.popupVersion
	drain(t, m, m.resumeReady(request{action: actResume, version: p.version}, page("a", "b")))
	require.That(t, len(p.options) == 20 && p.nextPage == "b", len(p.options), p.nextPage)
	p.moveTo(m, 19)
	cmd := m.resumeScrolled(p, 1)
	require.That(t, cmd != nil && p.resumeBusy, "no page requested")
	for range 3 {
		press(t, m, key(tea.KeyDown))
		require.That(t, m.resumeScrolled(p, 1) == nil, "queued a second page")
	}
	require.That(t, p.selected == 19, "wrapped past the end", p.selected)
	drain(t, m, m.resumeReady(request{action: actResume, version: p.version, cursor: "b"}, page("b", "c")))
	require.That(t, len(p.options) == 40 && p.selected == 19 && p.nextPage == "c" && !p.resumeBusy, len(p.options), p.selected)
	require.That(t, m.resumeScrolled(p, 1) == nil, "loaded far from the end")
	require.That(t, m.resumeScrolled(p, -1) == nil && m.resumeScrolled(nil, 1) == nil, "upward or missing popup loaded")
}

func TestIndexedTitleLookupByID(t *testing.T) {
	m, d := modelFixture(t)
	m.logical, m.cur.logicalID = true, "outside"
	drain(t, m, m.requestTabTitles())
	var q proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &q)
	require.That(t, q.Indexed && q.Limit == 0 && len(q.LogicalIDs) == 1 && q.LogicalIDs[0] == "outside", q)
}

func TestResumeLegacyMissingTotal(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return map[string]any{"sessions": []proto.SessionSummary{{Name: "match"}, {Name: "other"}}}, nil
	})
	drain(t, m, m.openResume(false))
	expect(t, d, proto.MethodSessionsList, nil)
	drain(t, m, m.paste("match"))
	mustContain(t, m, "match")
	mustNotContain(t, m, "other")
	noRequest(t, d)
}
