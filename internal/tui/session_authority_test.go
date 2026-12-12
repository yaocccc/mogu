package tui

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func boundFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d := modelFixture(t)
	m.routes, m.logical = true, true
	x := m.cur
	x.session, x.logicalID, x.ready = "h", "L", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", SelectedRoute: "A", SelectionVersion: 7}
	return m, d, x
}

func replyToSubmit(state, reason string) handler {
	return func(f proto.Frame) (any, *proto.Error) {
		var p proto.SubmitParams
		_ = json.Unmarshal(f.Params, &p)
		return proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, RouteID: p.RouteID, State: state, Reason: reason}, nil
	}
}

func TestBoundTextAfterPreviewFailure(t *testing.T) {
	m, d, x := boundFixture(t)
	d.on(proto.MethodModelsPreview, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable}
	})
	drain(t, m, m.requestPreview(x.cwd))
	for range 2 {
		var p proto.ModelsPreviewParams
		expect(t, d, proto.MethodModelsPreview, &p)
		require.That(t, p.Cwd == x.cwd, p)
	}
	noRequest(t, d)
	x.snapshot.Meta.Busy, x.snapshot.Meta.SwitchState = true, "transferring"
	x.snapshot.Meta.Intents = []string{"next"}
	d.on(proto.MethodSessionSubmit, replyToSubmit("completed", ""))
	x.editor.SetValue("next text")
	drain(t, m, m.send(false))
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	if p.Session != "h" || p.RouteID != "A" || p.ExpectedSelectionVersion == nil || *p.ExpectedSelectionVersion != 7 || p.Intent != "next" || p.Text != "next text" || x.editor.Value() != "" {
		t.Fatal(p)
	}
	// A busy, unsegmented Pi file on the active selection retains its old
	// default even when an older daemon omits intents and preview failed.
	meta := &x.snapshot.Meta
	meta.SwitchState, meta.Intents = "", nil
	meta.File, meta.Source, meta.ActiveRoute = "/remote/session.jsonl", "pi", meta.SelectedRoute
	x.editor.SetValue("steer text")
	drain(t, m, m.send(false))
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Intent == "steer" && p.RouteID == "A", p)

	// Missing capabilities cannot authorize an attachment, or pick a route for a new session.
	x.images = []view.Image{{Data: "AQID", MimeType: "image/png"}}
	x.editor.SetValue("[image1]")
	require.That(t, m.send(false) == nil && x.editor.Value() == "[image1]", "image sent without capabilities")
	drain(t, m, m.newDraft())
	m.cur.editor.SetValue("new session")
	require.That(t, m.send(false) == nil && m.cur.editor.Value() == "new session", "created without directory")
	noRequest(t, d)
}

func TestResumeChangedRefreshesScopedFirstPage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		all, hidden bool
	}{{"project", false, false}, {"all", true, false}, {"hidden", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			m.logical = true
			rows := func(ids ...string) []proto.SessionSummary {
				var result []proto.SessionSummary
				for _, id := range ids {
					result = append(result, proto.SessionSummary{LogicalID: id, Name: "find " + id, Source: "codex"})
				}
				return result
			}
			list := func(ids ...string) handler {
				return func(proto.Frame) (any, *proto.Error) {
					return proto.SessionsListResult{Sessions: rows(ids...), Next: "page2"}, nil
				}
			}
			d.on(proto.MethodSessionsList, list("cold", "keep"))
			drain(t, m, m.resumeScope(tc.all, tc.hidden))
			var scope proto.SessionsListParams
			expect(t, d, proto.MethodSessionsList, &scope)
			p := m.top()
			p.edit.SetValue("find")
			p.moveTo(m, 1)
			old := request{method: proto.MethodSessionsList, action: actResume, version: p.version, cursor: "page2"}
			d.on(proto.MethodSessionsList, list("keep", "other")) // peer hid (or, in Hidden, restored) cold
			drain(t, m, event(m, proto.EventSessionsChanged, struct{}{}))
			seen := false
			for len(d.requests) > 0 {
				f := req(t, d)
				if f.Method == proto.MethodSessionsList {
					var got proto.SessionsListParams
					_ = json.Unmarshal(f.Params, &got)
					if got.Limit == scope.Limit {
						require.That(t, reflect.DeepEqual(got, scope) && got.Cursor == "", scope, got)
						seen = true
					}
				}
			}
			drain(t, m, m.receive(client.Message{Tag: old, Frame: proto.Frame{Result: raw(proto.SessionsListResult{Sessions: rows("stale")})}}))
			o, ok := p.chosen()
			if !seen || !ok || o.value != "logical:keep" || p.edit.Value() != "find" || p.version == old.version || p.selected != 0 || len(p.options) != 2 || p.options[1].value != "logical:other" || p.nextPage != "page2" {
				t.Fatal(seen, p.options, p.selected, p.edit.Value())
			}
		})
	}
}

func TestColdHideThenPeerRestoreReturnsToSidebar(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	row := proto.SessionSummary{LogicalID: "cold", Source: "codex", Cwd: m.opts.Cwd, Name: "Cold Codex"}
	listed := func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{row}}, nil
	}
	d.on(proto.MethodSessionsList, listed)
	drain(t, m, m.openResume(false))
	expect(t, d, proto.MethodSessionsList, nil)
	press(t, m, key('d', tea.ModCtrl))
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) { return proto.SessionsListResult{}, nil })
	press(t, m, key('y'))
	var ref proto.LogicalRef
	expect(t, d, proto.MethodSessionsHide, &ref)
	visible := func() bool {
		return slices.ContainsFunc(m.sideEntries(), func(e sideEntry) bool { return e.sum.LogicalID == row.LogicalID })
	}
	if ref.LogicalID != row.LogicalID || !m.hidden[row.LogicalID] || visible() {
		t.Fatal(ref, m.hidden, m.sideEntries())
	}
	press(t, m, key(tea.KeyEsc)) // exercise the ordinary sidebar request alone
	d.on(proto.MethodSessionsList, listed)
	drain(t, m, event(m, proto.EventSessionsChanged, struct{}{}))
	if m.hidden[row.LogicalID] || !visible() || len(m.running) != 0 {
		t.Fatal(m.hidden, m.sideEntries(), m.running)
	}
	m.hidden[row.LogicalID] = true
	m.openedLive = true
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) { return proto.SessionsListResult{}, nil })
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{{Session: "now-live", LogicalID: row.LogicalID, Cwd: row.Cwd}}}))
	require.That(t, !m.hidden[row.LogicalID] && visible(), "live visibility lost")
}

func TestFreshMetaReleasesReceiptWithoutResending(t *testing.T) {
	m, d, x := boundFixture(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("queued", ""))
	x.editor.SetValue("old body")
	drain(t, m, m.send(false))
	var old proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &old)
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 1}))
	require.That(t, x.operations[old.OperationID].State == "queued", "transcript-only patch dropped receipt")
	x.editor.SetValue("new input")
	d.on(proto.MethodOperationsGet, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeNotFound, Message: "missing"}
	})
	meta := x.meta()
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 2, Meta: &meta}))
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsGet, &ref)
	if ref.OperationID != old.OperationID || len(x.operations) != 0 || strings.Contains(strings.Join(m.extraLines(x, 100), ""), "排队") || x.editor.Value() != "new input" {
		t.Fatal(ref, x.operations, x.editor.Value())
	}
	d.on(proto.MethodSessionSubmit, replyToSubmit("completed", ""))
	drain(t, m, m.send(false))
	var next proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &next)
	require.That(t, next.OperationID != old.OperationID && next.Text == "new input" && next.Session == "h", next)
	// The terminal event may follow the meta and the unsuccessful lookup.
	failed := proto.OperationStatus{LogicalID: "L", OperationID: old.OperationID, State: "failed", Reason: "writer_unavailable"}
	for range 2 {
		drain(t, m, event(m, proto.EventSessionOperationChanged, failed))
	}
	if x.editor.Value() != "old body" || len(x.unsent) != 0 {
		t.Fatal(x.editor.Value(), x.unsent)
	}
	noRequest(t, d)
}

func TestLateSubmitReplyDoesNotOwnNewInput(t *testing.T) {
	m, d, x := boundFixture(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", ""))
	x.editor.SetValue("first")
	if msg := m.send(false)(); msg != nil {
		t.Fatal(msg)
	}
	var first proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &first)
	meta := x.meta()
	meta.PendingOperations = []proto.OperationStatus{{OperationID: first.OperationID, LogicalID: "L", State: "accepted"}}
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 1, Meta: &meta}))
	meta.PendingOperations = nil
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 2, Meta: &meta}))
	x.editor.SetValue("second")
	next := m.send(false)
	require.That(t, next != nil && x.sending && x.sendingOp != first.OperationID, "ended run still owns composer")
	select {
	case old := <-m.conn.Events():
		drain(t, m, m.receive(old))
	case <-time.After(2 * time.Second):
		t.Fatal("missing first submit reply")
	}
	if !x.sending || x.echo == nil || x.echo.text != "second" || len(x.operations) != 1 {
		t.Fatal("late receipt replaced new input", x.operations)
	}
	drain(t, m, next)
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Text == "second" && p.OperationID != first.OperationID, p)
	noRequest(t, d)
}

func TestDeliveredFailuresDoNotRestoreBody(t *testing.T) {
	for _, reason := range []string{"interrupted", "turn_failed"} {
		t.Run(reason, func(t *testing.T) {
			m, d, x := boundFixture(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("failed", reason))
			x.editor.SetValue("already delivered")
			drain(t, m, m.send(false))
			expect(t, d, proto.MethodSessionSubmit, nil)
			if x.editor.Value() != "" || len(x.unsent) != 0 || len(x.operations) != 0 {
				t.Fatal(x.editor.Value(), x.operations)
			}
			noRequest(t, d)
		})
	}
}

func TestSubmitUnwrittenRestoresBody(t *testing.T) {
	for _, reason := range []string{"not_accepted", "writer_unavailable", "writer_closed", "binding_changed", "route_unavailable", "history_unavailable", "cleanup_pending", "preparation_failed", "writer_busy", "settings_unconfirmed", "unsupported_thinking", "model_catalog_timeout", "model_catalog_unavailable"} {
		t.Run(reason, func(t *testing.T) {
			m, d, x := boundFixture(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("failed", reason))
			x.editor.SetValue("  body unchanged  ")
			drain(t, m, m.send(false))
			expect(t, d, proto.MethodSessionSubmit, nil)
			if x.editor.Value() != "  body unchanged  " || len(x.unsent) != 0 || len(x.operations) != 0 {
				t.Fatal(x.editor.Value(), x.operations)
			}
			noRequest(t, d)
		})
	}
}
