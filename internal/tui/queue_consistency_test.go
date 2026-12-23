package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestTUIRoutedIntentMatrix(t *testing.T) {
	cases := []struct {
		name             string
		busy             bool
		activeRoute      string
		selectedRoute    string
		selectedThinking string
		localRoute       string
		localThinking    string
		intents          []string
		follow           bool
		want             string
	}{
		{name: "idle enter next", busy: false, activeRoute: "A", selectedRoute: "A", intents: []string{"next"}, want: "next"},
		{name: "idle enter blocked empty", busy: false, activeRoute: "A", selectedRoute: "A", intents: []string{}, want: ""},
		{name: "idle enter nil intents", busy: false, activeRoute: "A", selectedRoute: "A", intents: nil, want: "next"},
		{name: "busy enter steer over next and followUp", busy: true, activeRoute: "A", selectedRoute: "A", intents: []string{"next", "steer", "followUp"}, want: "steer"},
		{name: "busy enter steer over next", busy: true, activeRoute: "A", selectedRoute: "A", intents: []string{"steer", "next"}, want: "steer"},
		{name: "busy enter next when steer unsupported", busy: true, activeRoute: "A", selectedRoute: "A", intents: []string{"next"}, want: "next"},
		{name: "busy enter followUp fallback matches web", busy: true, activeRoute: "A", selectedRoute: "A", intents: []string{"followUp"}, want: "followUp"},
		{name: "busy enter empty intents refused", busy: true, activeRoute: "A", selectedRoute: "A", intents: []string{}, want: ""},
		{name: "busy alt+enter explicit followUp", busy: true, activeRoute: "A", selectedRoute: "A", intents: []string{"next", "steer", "followUp"}, follow: true, want: "followUp"},
		{name: "busy alt+enter falls back to next", busy: true, activeRoute: "A", selectedRoute: "A", intents: []string{"steer", "next"}, follow: true, want: "next"},
		{name: "busy alt+enter steer only refused", busy: true, activeRoute: "A", selectedRoute: "A", intents: []string{"steer"}, follow: true, want: ""},
		{name: "local route change forces next on enter", busy: true, activeRoute: "A", selectedRoute: "A", localRoute: "B", intents: []string{"steer", "followUp", "next"}, want: "next"},
		{name: "local route change forces next on alt+enter", busy: true, activeRoute: "A", selectedRoute: "A", localRoute: "B", intents: []string{"steer", "followUp", "next"}, follow: true, want: "next"},
		{name: "local thinking change forces next", busy: true, activeRoute: "A", selectedRoute: "A", selectedThinking: "low", localRoute: "A", localThinking: "high", intents: []string{"steer", "followUp", "next"}, want: "next"},
		{name: "shared route mismatch forces next", busy: true, activeRoute: "A", selectedRoute: "B", intents: []string{"steer", "next"}, want: "next"},
		{name: "empty active route with selected route forces next", busy: true, activeRoute: "", selectedRoute: "A", intents: []string{"steer", "next"}, want: "next"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newTab()
			x.localRoute, x.localThinking = tc.localRoute, tc.localThinking
			x.snapshot.Meta = proto.SessionMeta{
				Busy:    tc.busy,
				Intents: slices.Clone(tc.intents),
				SessionInfo: proto.SessionInfo{
					ActiveRoute:      tc.activeRoute,
					SelectedRoute:    tc.selectedRoute,
					SelectedThinking: tc.selectedThinking,
				},
			}
			got := routedIntent(x, tc.follow)
			require.Thatf(t, got == tc.want, "routedIntent(%s) = %q, want %q", tc.name, got, tc.want)
		})
	}
}

func TestTUIQueueCancelDequeueReadOnlyAndSessionScope(t *testing.T) {
	m, d, x := ownerFixture(t)
	x.logicalID = "L"
	x.snapshot.Meta.LogicalID = "L"
	x.snapshot.Meta.Actions.Dequeue = true
	x.snapshot.Meta.Steering = []string{"native-steer"}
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
	require.That(t, strings.Contains(rows, "my queued next") && !strings.Contains(rows, m.keyLabel("app.message.dequeue")), rows)
	press(t, m, dequeueKey(m))
	noQueuedRequest(t, d)

	// Writable: Alt+Up cancels Mogu InputQueue head first (never calling session.dequeue).
	x.snapshot.Meta.ReadOnly = false
	d.on(proto.MethodSessionCancelPending, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{OperationID: "local-q", LogicalID: "L", State: "cancelled", Seq: 8}, nil
	})
	press(t, m, dequeueKey(m))
	var cancelRef proto.OperationRef
	expect(t, d, proto.MethodSessionCancelPending, &cancelRef)
	require.That(t, cancelRef.Session == x.session && cancelRef.OperationID == "local-q", cancelRef)
	noQueuedRequest(t, d)

	// Once local InputQueue is empty (only foreign op remains), Alt+Up withdraws native queue.
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
		s.PendingOperations = []proto.OperationStatus{{OperationID: "foreign-q", LogicalID: "OTHER", State: "queued", Seq: 2}}
		s.QueuedPreviews = nil
		s.Actions.Dequeue = true
	})
	require.That(t, !x.hasQueuedNext())
	d.on(proto.MethodSessionDequeue, fixedReply(proto.DequeueResult{Steering: []string{"native-steer"}}, nil))
	press(t, m, dequeueKey(m))
	onlyOwnerAction(t, d, x, proto.MethodSessionDequeue)
	require.That(t, x.editor.Value() == "native-steer", x.editor.Value())
}

func TestTUIStopWithPendingAndResumeAfterPause(t *testing.T) {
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
