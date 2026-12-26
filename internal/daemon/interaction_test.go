package daemon

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSessionInteractionDialogDeadline(t *testing.T) {
	t.Parallel()
	h := &handle{s: &Server{}}
	w := new(execution.Session)
	h.routes.writer = w
	s := &h.interaction
	ev := driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", Dialog: &driver.Dialog{
		ID: "wait", Method: "confirm", Title: "Allow?", CanApproveOnce: true, TimeoutMS: 2000,
	}}
	before := time.Now().Add(2000 * time.Millisecond)
	waiting, _ := s.receive(w, ev, "", func() dialogTrust { return dialogTrust{path: "/work", pending: true} })
	after := time.Now().Add(2000 * time.Millisecond)
	at := waiting.deadline()
	require.That(t, !at.Before(before) && !at.After(after))
	var m proto.SessionMeta
	s.project(&m)
	require.That(t, h.busy() && len(m.Dialogs) == 0 && m.Status != proto.StatusWaiting && h.nextAlarm().Equal(at))

	ev.Dialog = &driver.Dialog{ID: "claimed", Method: "confirm", Title: "Allow?", CanApproveOnce: true, TimeoutMS: 1}
	claimed, action := s.receive(w, ev, "", func() dialogTrust { return dialogTrust{trusted: true} })
	require.That(t, action == dialogApprove && h.nextAlarm().Equal(at))
	require.That(t, len(slices.Collect(s.expire(at.Add(-time.Millisecond)))) == 0)
	expired := slices.Collect(s.expire(at))
	require.That(t, len(expired) == 1 && expired[0] == waiting && h.busy() && h.nextAlarm().IsZero())

	// Unknown delivery takes precedence even if the error also says not written.
	err := errors.Join(driver.ErrDeliveryUnknown, driver.ErrAnswerNotWritten)
	s.resolve(claimed, claimed.view.ID, true, err, at)
	require.That(t, len(slices.Collect(s.expire(at.Add(time.Hour)))) == 0 && h.busy())
	ev.Kind = driver.ApprovalEnded
	s.receive(w, ev, "", nil)
	require.That(t, !h.busy())
}

func TestSessionInteractionDialogRetry(t *testing.T) {
	t.Parallel()
	var s sessionInteraction
	ev := driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", Dialog: &driver.Dialog{
		ID: "ask", Method: "input", Title: "Name?", TimeoutMS: 60000,
	}}
	r, _ := s.receive(new(execution.Session), ev, "", nil)
	var before proto.SessionMeta
	s.project(&before)
	first, deadline := r.view.ID, s.nextDeadline()
	answer := "Ada"
	v := proto.DialogResponse{Dialog: first, Value: &answer}
	_, err := s.claimReply(r, v, trustDirectory{})
	require.NoError(t, err)
	require.That(t, s.nextDeadline().IsZero())
	s.resolve(r, first, true, driver.ErrAnswerNotWritten, deadline.Add(-time.Millisecond))
	var retry proto.SessionMeta
	s.project(&retry)
	require.That(t, before.Dialogs[0].ID == first && retry.Dialogs[0].ID != first && s.nextDeadline().Equal(deadline))
	require.That(t, s.lookup(first) == nil && retry.Status == proto.StatusWaiting)

	v.Dialog = retry.Dialogs[0].ID
	_, err = s.claimReply(r, v, trustDirectory{})
	require.NoError(t, err)
	// The same native occurrence is claimed again. A stale result for the
	// first public token cannot clear it or cause a second cancellation.
	_, pending := s.resolve(r, first, true, nil, deadline)
	require.That(t, !pending && s.active())
	result, pending := s.resolve(r, v.Dialog, true, driver.ErrAnswerNotWritten, deadline)
	require.That(t, pending && result == dialogExpired && !s.active())
}

func TestSessionInteractionDialogDeadlineNotBeforeAdapterDeadline(t *testing.T) {
	t.Parallel()
	var s sessionInteraction
	w := new(execution.Session)
	const timeoutMS = 2000
	for range 200 {
		adapterDeadline := time.Now().Add(timeoutMS * time.Millisecond)
		ev := driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", Dialog: &driver.Dialog{
			ID: "timed", Method: "confirm", Title: "Quick?", TimeoutMS: timeoutMS,
		}}
		r, _ := s.receive(w, ev, "", nil)
		got := r.deadline()
		require.Thatf(t, !got.Before(adapterDeadline), "daemon deadline %v precedes adapter deadline %v", got, adapterDeadline)
		s.remove(r.view.ID)
	}
}
