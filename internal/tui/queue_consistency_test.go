package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPlainSendAlwaysNext(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"idle", "busy", "slash prompt", "only steer offered", "thinking mismatch"} {
		t.Run(tc, func(t *testing.T) {
			m, d := modelFixture(t)
			x := focusLive(t, m, d, "a")
			s := &x.snapshot.Meta
			s.Busy, s.Intents = tc != "idle", []string{"next", "steer"}
			draft := "ordinary"
			switch tc {
			case "only steer offered":
				s.Intents = []string{"steer"}
			case "slash prompt":
				draft = "/custom-prompt words"
			case "thinking mismatch":
				s.ActiveThinking = "other"
			}
			x.editor.SetValue(draft)
			press(t, m, key(tea.KeyEnter))
			var p proto.SubmitParams
			expect(t, d, proto.MethodSessionSubmit, &p)
			require.That(t, p.Intent == "next" && p.OperationID != "" && p.Text == draft && p.Session == x.session && x.editor.Value() == "", p)
			noQueuedRequest(t, d)
		})
	}
}

func TestExplicitSteerGates(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"new", "idle", "not offered", "route", "thinking", "read only", "syncing", "command", "no active route"} {
		t.Run(tc, func(t *testing.T) {
			m, d := modelFixture(t)
			x := m.cur
			if tc != "new" {
				x = focusLive(t, m, d, "a")
			}
			s := &x.snapshot.Meta
			s.Busy, s.Intents, s.ActiveRoute, s.ActiveThinking = true, []string{"next", "steer"}, "A", "low"
			x.nextRouteID, x.nextThinking = "A", "low"
			draft := "keep [image1]"
			switch tc {
			case "idle":
				s.Busy = false
			case "not offered":
				s.Intents = []string{"next"}
			case "route":
				x.nextRouteID = "B"
			case "thinking":
				x.nextThinking = "high"
			case "read only":
				s.ReadOnly = true
			case "syncing":
				x.ready = false
			case "command":
				draft = "/help [image1]"
			case "no active route":
				s.ActiveRoute = ""
			}
			x.editor.SetValue(draft)
			x.images = append(x.images, imgA)
			press(t, m, key(tea.KeyEnter, tea.ModAlt))
			noQueuedRequest(t, d)
			require.That(t, x.editor.Value() == draft && len(x.images) == 1 && x.images[0] == imgA && !x.sending && !x.creating && m.cur == x && len(m.modals) == 0, "steer consumed draft or started action")
		})
	}
}

func TestTUIQueueCancelReadOnlyAndSessionScope(t *testing.T) {
	t.Parallel()
	m, d, x := ownerFixture(t)
	x.logicalID = "L"
	x.snapshot.Meta.LogicalID = "L"
	x.unsent = map[string]echo{"different-id": {draft: "my queued next", source: "L"}}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{
		{OperationID: "foreign-q", LogicalID: "OTHER", State: "queued", Seq: 2},
		{OperationID: "local-q", LogicalID: "L", State: "queued", Seq: 2},
	}
	x.snapshot.Meta.QueuedPreviews = map[string]proto.QueuedPreview{
		"local-q": {Text: "my queued next"},
	}

	// Only operations matching this session are surfaced and targeted.
	queued := x.queuedNextOperations()
	require.That(t, len(queued) == 1 && queued[0].OperationID == "local-q", queued)

	// ReadOnly suppresses local cancel shortcut and hint.
	x.snapshot.Meta.ReadOnly = true
	rows := strings.Join(m.queueLines(x, 80), "\n")
	require.That(t, strings.Contains(rows, "my queued next") && !strings.Contains(rows, m.keyLabel("app.message.cancelPending")), rows)
	press(t, m, key(tea.KeyUp, tea.ModAlt))
	noQueuedRequest(t, d)

	x.snapshot.Meta.ReadOnly = false
	d.on(proto.MethodSessionCancelPending, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{OperationID: "local-q", LogicalID: "L", State: "cancelled", Seq: 8}, nil
	})
	press(t, m, key(tea.KeyUp, tea.ModAlt))
	var cancelRef proto.OperationRef
	expect(t, d, proto.MethodSessionCancelPending, &cancelRef)
	require.That(t, cancelRef.Session == x.session && cancelRef.OperationID == "local-q", cancelRef)
	noQueuedRequest(t, d)

	patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
		s.PendingOperations = []proto.OperationStatus{{OperationID: "foreign-q", LogicalID: "OTHER", State: "queued", Seq: 2}}
		s.QueuedPreviews = nil
	})
	press(t, m, key(tea.KeyUp, tea.ModAlt))
	noQueuedRequest(t, d)
	require.That(t, x.editor.Value() == "", "restored a foreign preview")
}

func TestTUIStopWithPendingAndResumeAfterPause(t *testing.T) {
	t.Parallel()
	m, d, x := ownerFixture(t)
	x.logicalID = "L"
	x.snapshot.Meta.LogicalID = "L"
	x.snapshot.Meta.Busy = true
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{
		{OperationID: "run", LogicalID: "L", State: "accepted", Seq: 5},
		{OperationID: "later", LogicalID: "L", State: "queued", Seq: 2},
	}

	// Esc while busy sends guarded session.abort without cancelling or resuming the queue.
	d.on(proto.MethodSessionAbort, fixedReply(struct{}{}, nil))
	press(t, m, key(tea.KeyEscape))
	var abortRef proto.SessionRef
	expect(t, d, proto.MethodSessionAbort, &abortRef)
	require.That(t, abortRef.Session == x.session && abortRef.Operation == "run" && abortRef.BindingEpoch != nil && *abortRef.BindingEpoch == 4, abortRef)
	noQueuedRequest(t, d)

	// While still busy with paused queue, resume is not offered.
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
		s.QueuePaused = true
	})
	require.That(t, m.pendingAction(x) == "")

	// Once idle with paused queue and no unknown receipt, pendingAction offers resume.
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
		s.Busy = false
		s.PendingOperations = []proto.OperationStatus{{OperationID: "later", LogicalID: "L", State: "queued", Seq: 2}}
	})
	require.That(t, m.pendingAction(x) == pendingResume)
	d.on(proto.MethodSessionResumePending, fixedReply(struct{}{}, nil))
	drain(t, m, m.runPendingAction(x))
	var resumeRef proto.SessionRef
	expect(t, d, proto.MethodSessionResumePending, &resumeRef)
	require.That(t, resumeRef.Session == x.session, resumeRef)
	noQueuedRequest(t, d)
}
