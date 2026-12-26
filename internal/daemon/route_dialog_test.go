package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type answeringDriver struct {
	driver.Driver
	entered chan struct{}
	release chan error
	binding driver.Binding
}
type answeringBinding struct {
	driver.Binding
	entered chan struct{}
	release chan error
}

func (d *answeringDriver) DirectoryTrustScope(owner driver.Driver) string {
	if owner == d {
		return "test"
	}
	return ""
}

func (d *answeringDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Driver.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	d.binding = b
	return answeringBinding{b, d.entered, d.release}, nil
}
func (b answeringBinding) Answer(ctx context.Context, _ driver.Answer) error {
	if b.entered != nil {
		select {
		case b.entered <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case err := <-b.release:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func newAnsweringHandle(t *testing.T, ad *answeringDriver) (*handle, *routeDialog) {
	t.Helper()
	reg, err := driver.NewRegistry(driver.Instance{ID: "worker", Kind: "test", Driver: ad, Health: driver.Ready})
	require.NoError(t, err)
	index, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	t.Cleanup(func() { _ = index.Close() })
	h := newHandle(&Server{ctx: t.Context(), backends: reg, index: index, ledger: index}, "", "/work")
	h.logicalID = "sess"
	w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{CWD: "/work", Epoch: 1})
	require.NoError(t, err)
	t.Cleanup(func() { close(h.done); _ = w.Close(); h.ops.Wait() })
	h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
	dlg := &routeDialog{
		writer: w,
		key:    driver.Answer{ID: "dlg-1", Source: w.Source(), TurnID: "t1"},
		view:   proto.Dialog{ID: "pub-1", BindingEpoch: 1, Method: "confirm", TrustSession: true},
		phase:  dialogClaimed,
	}
	h.interaction.dialogs = map[string]*routeDialog{dlg.view.ID: dlg}
	return h, dlg
}

func submitGrant(h *handle, dlg *routeDialog) <-chan error {
	reply := make(chan error, 1)
	a := dlg.key
	a.ApproveOnce = true
	h.submitRouteAnswer(dlg, a, func(err error) { reply <- err })
	return reply
}

func awaitGrant(t *testing.T, h *handle, reply <-chan error) error {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case err := <-reply:
			return err
		case cb := <-h.jobs:
			cb()
		case <-timeout:
			t.Fatal("timed out waiting for actor callback")
		}
	}
}

func TestSubmitRouteAnswerCleansUpWhileReleasing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		answerErr  error
		wantActive bool
	}{
		{"accepted", nil, false},
		{"not_written", driver.ErrAnswerNotWritten, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ad := &answeringDriver{Driver: drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"}), release: make(chan error, 1)}
			ad.release <- tc.answerErr
			h, dlg := newAnsweringHandle(t, ad)
			_, ok := h.routes.beginRelease()
			require.That(t, ok)
			err := awaitGrant(t, h, submitGrant(h, dlg))
			pe, ok := err.(*proto.Error)
			require.That(t, ok && pe.Code == proto.CodeUnavailable && pe.Reason == "stale_binding", err)
			require.That(t, !h.s.sessionTrusted(h.logicalID), "releasing writer granted session trust")
			require.Thatf(t, h.routes.trustPending == 0, "trustPending leaked: %d", h.routes.trustPending)
			require.Thatf(t, h.interaction.active() == tc.wantActive, "interaction active=%v want %v", h.interaction.active(), tc.wantActive)
			if tc.wantActive {
				require.That(t, len(h.interaction.visible) == 1 && dlg.phase == dialogManualRetry, dlg.phase, h.interaction.visible)
			}
		})
	}
}

// ApprovalEnded alone is normal. BindingExited invalidates an in-flight grant
// even before the actor has processed EOF.
func TestSessionTrustRejectsEndedWriterBeforeEOF(t *testing.T) {
	for _, tc := range []struct {
		name      string
		exitAfter bool
		wantTrust bool
	}{
		{"binding_exited_before_eof", true, false},
		{"standalone_approval_ended_alive", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"})
			entered, release := make(chan struct{}, 1), make(chan error, 1)
			ad := &answeringDriver{Driver: fake, entered: entered, release: release}
			h, dlg := newAnsweringHandle(t, ad)
			w := dlg.writer
			reply := submitGrant(h, dlg)
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("Answer did not enter")
			}

			nextEvent := func(want driver.EventKind) driver.Event {
				t.Helper()
				for ev := range w.Events() {
					if ev.Kind == want {
						return ev
					}
				}
				t.Fatalf("events closed before %v", want)
				return driver.Event{}
			}
			endedEv := driver.Event{Kind: driver.ApprovalEnded, TurnID: "t1", Dialog: &driver.Dialog{ID: "dlg-1"}}
			require.NoError(t, fake.Emit(ad.binding, endedEv))
			h.routeDialogEvent(w, nextEvent(driver.ApprovalEnded))
			if tc.exitAfter {
				require.NoError(t, fake.Emit(ad.binding, driver.Event{Kind: driver.BindingExited}))
				nextEvent(driver.BindingExited)
			}

			release <- nil
			replyErr := awaitGrant(t, h, reply)
			require.That(t, h.s.sessionTrusted(h.logicalID) == tc.wantTrust, tc.name)
			require.Thatf(t, h.routes.trustPending == 0, "trustPending leaked: %d", h.routes.trustPending)
			if tc.wantTrust {
				require.NoError(t, replyErr)
			} else {
				pe, ok := replyErr.(*proto.Error)
				require.That(t, ok && pe.Code == proto.CodeUnavailable && pe.Reason == "stale_binding", replyErr)
			}
		})
	}
}

func TestSessionTrustConcurrentGrants(t *testing.T) {
	for _, tc := range []struct {
		name string
		last error
	}{
		{"both_fail", driver.ErrAnswerNotWritten},
		{"second_succeeds", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ad := &answeringDriver{Driver: drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"}), release: make(chan error, 1)}
			h, first := newAnsweringHandle(t, ad)
			second := *first
			second.view.ID, second.key.ID = "pub-2", "dlg-2"
			h.interaction.dialogs[second.view.ID] = &second

			// Hold the first callback until both grants are in flight.
			one := submitGrant(h, first)
			ad.release <- driver.ErrAnswerNotWritten
			completeFirst := <-h.jobs
			two := submitGrant(h, &second)
			waiting, action := h.interaction.receive(first.writer, driver.Event{
				Kind: driver.ApprovalRequested, Source: first.writer.Source(), TurnID: "t1",
				Dialog: &driver.Dialog{ID: "waiting", Title: "waiting", Method: "confirm", CanApproveOnce: true},
			}, "", h.dialogTrust)
			require.That(t, action == dialogIgnore && waiting.phase == dialogWaitingTrust, action, waiting)
			completeFirst()
			require.That(t, <-one != nil)
			require.That(t, waiting.phase == dialogWaitingTrust && !h.s.sessionTrusted(h.logicalID), waiting.phase)

			ad.release <- tc.last
			err := awaitGrant(t, h, two)
			require.That(t, h.routes.trustPending == 0 && first.phase == dialogManualRetry)
			if tc.last != nil {
				require.That(t, err != nil && waiting.phase == dialogPromptable && !h.s.sessionTrusted(h.logicalID), err, waiting.phase)
			} else {
				require.NoError(t, err)
				require.That(t, waiting.phase == dialogClaimed && h.s.sessionTrusted(h.logicalID), waiting.phase)
				ad.release <- nil
				reviewGuardPost(t, h)
				require.That(t, h.interaction.lookup(waiting.view.ID) == nil)
			}
		})
	}
}

func TestSessionTrustClearedOnLogicalDelete(t *testing.T) {
	for _, tc := range []struct {
		name         string
		retireBefore bool
	}{
		{"live_handle", false},
		{"cold_retired_handle", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"})
			reg, err := driver.NewRegistry(driver.Instance{ID: "worker", Kind: "test", Driver: fake, Health: driver.Ready})
			require.NoError(t, err)
			cwd := t.TempDir()
			s, err := New(Config{Token: "test-token", Cwd: cwd, Backends: reg, NoPlanUsage: true})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })

			logicalID := "logical-del-" + tc.name
			h := newHandle(s, "", cwd)
			h.logicalID = logicalID
			h.availability = "available"
			h.phase = proto.PhaseLive
			w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{CWD: cwd, Epoch: 1})
			require.NoError(t, err)
			h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
			require.NoError(t, s.startHandle(h))
			s.trustSession(logicalID)

			if tc.retireBefore {
				// Release writer and retire the cold handle; session trust must survive until deletion.
				closed := make(chan error, 1)
				require.That(t, h.post(func() {
					h.releaseRouteWriter(releaseGraceful, func(err error) {
						h.retire("cold")
						closed <- err
					})
				}))
				require.NoError(t, <-closed)
				<-h.done
				require.That(t, s.recoveryHandle(logicalID) == nil, "expected cold handle retired")
				require.That(t, s.sessionTrusted(logicalID), "session trust lost on cold handle retirement")
			}

			// A failed deletion must NOT clear session trust.
			deleteErr := errors.New("native delete failed")
			err = s.withLogicalMutation(t.Context(), catalog.Logical{ID: logicalID}, false, nil, func(nativeCommit) error {
				return deleteErr
			})
			require.That(t, errors.Is(err, deleteErr), err)
			require.That(t, s.sessionTrusted(logicalID), "failed deletion cleared session trust")

			// A confirmed deletion clears session trust (and retires a live handle).
			err = s.withLogicalMutation(t.Context(), catalog.Logical{ID: logicalID}, false, nil, func(nativeCommit) error {
				return nil
			})
			require.NoError(t, err)
			if !tc.retireBefore {
				select {
				case <-h.done:
				case <-time.After(2 * time.Second):
					t.Fatal("live handle did not retire on deletion")
				}
			}
			require.That(t, !s.sessionTrusted(logicalID), "deleted session kept session trust")
			s.mu.Lock()
			remaining := len(s.trustedSessions)
			s.mu.Unlock()
			require.Thatf(t, remaining == 0, "trustedSessions leaked entries: %d", remaining)
		})
	}
}
