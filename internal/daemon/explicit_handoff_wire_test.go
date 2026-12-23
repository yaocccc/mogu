//go:build linux

package daemon_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func explicitHandoffFakes(t *testing.T, publicSrc []string, mutate func(*daemon.Config, *drivertest.Config, *drivertest.Config)) (cwd string, src *captureRouteFake, dst *captureRouteFake, f fixture, w *wire, routes map[string]string) {
	t.Helper()
	cwd = t.TempDir()
	srcCfg := drivertest.Config{
		Namespace:     "src",
		PublicHistory: publicSrc,
		Models: []driver.Model{
			{Provider: "p", ID: "src-1", Name: "Source 1"},
			{Provider: "p", ID: "src-2", Name: "Source 2"},
		},
	}
	dstCfg := drivertest.Config{
		Namespace:     "dst",
		PublicHistory: []string{"dst task"},
		Models: []driver.Model{
			{Provider: "p", ID: "dst-1", Name: "Dest 1"},
		},
	}
	var cfg daemon.Config
	if mutate != nil {
		mutate(&cfg, &srcCfg, &dstCfg)
	}
	src = &captureRouteFake{Fake: drivertest.New(srcCfg), opened: make(chan driver.Binding, 4)}
	dst = &captureRouteFake{Fake: drivertest.New(dstCfg), opened: make(chan driver.Binding, 4)}
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "src", Kind: "fake", Label: "Source", Health: driver.Ready, Driver: src},
		driver.Instance{ID: "dst", Kind: "fake", Label: "Destination", Health: driver.Ready, Driver: dst},
	)
	require.NoError(t, err)
	cfg.Token = "secret"
	cfg.Cwd = cwd
	cfg.StateDir = cwd + "/state"
	cfg.Backends = reg
	cfg.NoPlanUsage = true
	f, _ = recoveryDaemon(t, cfg)
	w = recoveryPeer(t, f)
	t.Cleanup(func() { _ = w.c.CloseNow() })
	preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	routes = map[string]string{
		"src-1": routeIDFor(preview, "src", "src-1"),
		"src-2": routeIDFor(preview, "src", "src-2"),
		"dst-1": routeIDFor(preview, "dst", "dst-1"),
	}
	require.That(t, routes["src-1"] != "" && routes["src-2"] != "" && routes["dst-1"] != "", routes)
	return cwd, src, dst, f, w, routes
}

func TestCrossInstanceOrdinarySubmissionRejected(t *testing.T) {
	cwd, src, dst, f, w, routes := explicitHandoffFakes(t, []string{"initial prompt", "same instance follow-up"}, nil)

	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "create-src",
		Cwd:        cwd,
		RouteID:    routes["src-1"],
	})
	h := opened.Session.Session
	snap := w.snapshot(h)
	require.That(t, snap.Meta.Source == "src", snap.Meta)

	// session.models on an existing session must be restricted to the owning instance.
	models := callResult[proto.ModelsResult](w, proto.MethodSessionModels, proto.SessionRef{Session: h})
	require.That(t, len(models.Routes) == 2, models.Routes)
	for _, r := range models.Routes {
		require.That(t, r.BackendID == "src", "foreign backend leaked into session.models", r)
	}

	// Same-instance submission works.
	v := snap.Meta.SelectionVersion
	first := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-first",
		RouteID:                  routes["src-1"],
		ExpectedSelectionVersion: &v,
		Intent:                   "next",
		Text:                     "initial prompt",
	})
	require.That(t, first.State == "accepted", first)
	srcBinding := <-src.opened
	require.NoError(t, src.Emit(srcBinding, driver.Event{Kind: driver.TurnEnded, TurnID: first.NativeReceipt}))
	w.waitCompleted(t, &first, "op-first", 3*time.Second, "first turn completes")

	// Cross-instance session.selectRoute is explicitly rejected.
	snap = w.snapshot(h)
	v = snap.Meta.SelectionVersion
	err := w.wait(w.send(proto.MethodSessionSelectRoute, proto.SelectRouteParams{
		Session:                  h,
		RouteID:                  routes["dst-1"],
		ExpectedSelectionVersion: &v,
	}), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffRequired, "expected cross-instance selectRoute rejection", err)

	// Cross-instance session.submit (localRoute=true, intent=next) is explicitly rejected
	// and never starts a destination writer or creates a destination session.
	err = w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-cross",
		RouteID:                  routes["dst-1"],
		LocalRoute:               true,
		ExpectedSelectionVersion: &v,
		Intent:                   "next",
		Text:                     "must not migrate",
	}), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffRequired, "expected cross-instance submit rejection", err)
	require.That(t, dst.Counts().Opened == 0 && dst.Counts().NativeSends == 0, dst.Counts())

	// Same-instance model switching (both shared selectRoute and localRoute submit) continues to work.
	sel := callResult[proto.SelectionResult](w, proto.MethodSessionSelectRoute, proto.SelectRouteParams{
		Session:                  h,
		RouteID:                  routes["src-2"],
		ExpectedSelectionVersion: &v,
	})
	require.That(t, sel.SelectionVersion == v+1, sel)
	second := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-same-model-switch",
		RouteID:                  routes["src-2"],
		ExpectedSelectionVersion: &sel.SelectionVersion,
		Intent:                   "next",
		Text:                     "same instance follow-up",
	})
	require.That(t, second.LogicalID == snap.Meta.LogicalID && second.State == "accepted", second)

	// Multi-client isolation: while peer 1 has an active turn and a queued same-instance message,
	// peer 2 attempting cross-instance submission is rejected without affecting peer 1's queue.
	queued := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-queued-same",
		RouteID:                  routes["src-1"],
		LocalRoute:               true,
		ExpectedSelectionVersion: &sel.SelectionVersion,
		Intent:                   "next",
		Text:                     "queued same instance",
	})
	require.That(t, queued.State == "queued", queued)

	peer2 := recoveryPeer(t, f)
	defer peer2.c.CloseNow()
	err = peer2.wait(peer2.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-peer2-cross",
		RouteID:                  routes["dst-1"],
		LocalRoute:               true,
		ExpectedSelectionVersion: &sel.SelectionVersion,
		Intent:                   "next",
		Text:                     "peer2 cross attempt",
	}), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffRequired, "expected peer2 cross-instance rejection", err)
	require.That(t, dst.Counts().Opened == 0 && dst.Counts().NativeSends == 0, dst.Counts())

	// Finish active turn and verify peer 1's queued same-instance message dispatches cleanly on src.
	require.NoError(t, src.Emit(srcBinding, driver.Event{Kind: driver.TurnEnded, TurnID: second.NativeReceipt}))
	w.waitCompleted(t, &second, "op-same-model-switch", 3*time.Second, "same-instance switch completes")
	waitFor(t, 3*time.Second, "queued same-instance accepted", func() bool {
		queued = callResult[proto.OperationStatus](w, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-queued-same"})
		return queued.State == "accepted"
	})
	require.NoError(t, src.Emit(srcBinding, driver.Event{Kind: driver.TurnEnded, TurnID: queued.NativeReceipt}))
	w.waitCompleted(t, &queued, "op-queued-same", 3*time.Second, "queued same-instance completes")
	require.That(t, src.Counts().NativeSends == 3 && dst.Counts().Opened == 0 && dst.Counts().NativeSends == 0, src.Counts(), dst.Counts())
}

func TestExplicitHandoffPreparesSanitizedDraftWithoutSideEffects(t *testing.T) {
	secretPrompt := "Check config API_KEY=TOPSECRET12345 please"
	publicReply := "Config checked cleanly."
	cwd, src, dst, _, w, routes := explicitHandoffFakes(t, []string{secretPrompt, publicReply}, nil)

	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "create-handoff-src",
		Cwd:        cwd,
		RouteID:    routes["src-1"],
	})
	h := opened.Session.Session
	snap := w.snapshot(h)
	v := snap.Meta.SelectionVersion

	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-secret",
		RouteID:                  routes["src-1"],
		ExpectedSelectionVersion: &v,
		Intent:                   "next",
		Text:                     secretPrompt,
	})
	srcBinding := <-src.opened
	require.NoError(t, src.AppendAssistant(srcBinding.Source().Key, op.NativeReceipt, "a1", publicReply))
	require.NoError(t, src.AppendAssistant(srcBinding.Source().Key, op.NativeReceipt, "a2", "PRIVATE_UNLISTED_TEXT"))
	require.NoError(t, src.Emit(srcBinding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
	w.waitCompleted(t, &op, "op-secret", 3*time.Second, "source turn completes")

	snap = w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Actions.Handoff && !s.Meta.Busy
	})
	beforeItems := len(snap.Items)
	beforeRoute := snap.Meta.SelectedRoute

	// Live handoff prepares a sanitized Markdown draft without starting dst or modifying src.
	draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session:       h,
		TargetBackend: "dst",
		Target: &proto.ActionTarget{
			BindingEpoch:     snap.Meta.BindingEpoch,
			Phase:            snap.Meta.Phase,
			SelectionVersion: snap.Meta.SelectionVersion,
		},
	})
	require.That(t, draft.TargetBackend == "dst" && draft.Cwd == cwd && draft.ProjectCwd == "", draft)
	require.That(t, strings.HasPrefix(draft.Text, "# Conversation Handoff"), draft.Text)
	require.That(t, strings.Contains(draft.Text, "API_KEY=[redacted]"), draft.Text)
	require.That(t, !strings.Contains(draft.Text, "TOPSECRET12345"), "credential leaked into handoff draft", draft.Text)
	require.That(t, strings.Contains(draft.Text, publicReply), draft.Text)
	require.That(t, !strings.Contains(draft.Text, "PRIVATE_UNLISTED_TEXT"), "non-public text leaked into handoff draft", draft.Text)
	require.That(t, strings.HasSuffix(draft.Text, "## Current Request\n\n"), draft.Text)

	// Zero destination writer starts, zero destination creations, zero destination prompts.
	require.That(t, dst.Counts().Opened == 0 && dst.Counts().Created == 0 && dst.Counts().NativeSends == 0, dst.Counts())
	// Source session remains untouched.
	afterSnap := w.snapshot(h)
	require.That(t, len(afterSnap.Items) == beforeItems && afterSnap.Meta.SelectedRoute == beforeRoute && src.Counts().NativeSends == 1, afterSnap.Meta, src.Counts())

	// Cold handoff (after closing the source writer) reads cold history without starting either writer.
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	coldSnap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseCold && s.Meta.Actions.Handoff
	})
	srcOpensBeforeCold := src.Counts().Opened
	coldDraft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session:       h,
		TargetBackend: "dst",
		Target: &proto.ActionTarget{
			BindingEpoch:     coldSnap.Meta.BindingEpoch,
			Phase:            coldSnap.Meta.Phase,
			SelectionVersion: coldSnap.Meta.SelectionVersion,
		},
	})
	require.That(t, coldDraft.Text == draft.Text, coldDraft.Text)
	require.That(t, src.Counts().Opened == srcOpensBeforeCold && dst.Counts().Opened == 0 && dst.Counts().NativeSends == 0, src.Counts(), dst.Counts())

	// Only explicit user submission on a new independent session creates and sends to dst.
	dstOpen := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "create-explicit-dst",
		Cwd:        coldDraft.Cwd,
		RouteID:    routes["dst-1"],
	})
	dstSnap := w.snapshot(dstOpen.Session.Session)
	dv := dstSnap.Meta.SelectionVersion
	finalText := coldDraft.Text + "Continue fixing the config."
	sent := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  dstOpen.Session.Session,
		OperationID:              "op-dst-explicit",
		RouteID:                  routes["dst-1"],
		ExpectedSelectionVersion: &dv,
		Intent:                   "next",
		Text:                     finalText,
	})
	require.That(t, sent.State == "accepted" && dst.Counts().NativeSends == 1, sent, dst.Counts())
	require.That(t, len(dst.Dispatches()) == 1 && dst.Dispatches()[0].Text == finalText, dst.Dispatches())
}

func TestExplicitHandoffPreservesPausedSourcePendingMessages(t *testing.T) {
	cwd, src, dst, _, w, routes := explicitHandoffFakes(t, []string{"first turn", "queued stay"}, nil)

	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "create-paused-src",
		Cwd:        cwd,
		RouteID:    routes["src-1"],
	})
	h := opened.Session.Session
	snap := w.snapshot(h)
	v := snap.Meta.SelectionVersion

	// Start turn 1 and queue turn 2 behind it.
	op1 := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-turn1",
		RouteID:                  routes["src-1"],
		ExpectedSelectionVersion: &v,
		Intent:                   "next",
		Text:                     "first turn",
	})
	srcBinding := <-src.opened
	op2 := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-queued",
		RouteID:                  routes["src-1"],
		ExpectedSelectionVersion: &v,
		Intent:                   "next",
		Text:                     "queued stay",
	})
	require.That(t, op2.State == "queued", op2)

	// While turn 1 is still busy, session.handoff must be rejected with handoff_busy.
	err := w.wait(w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session:       h,
		TargetBackend: "dst",
	}), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffBusy, err)

	// Fail turn 1 so the source writer becomes idle while op-queued remains paused on source.
	require.NoError(t, src.Emit(srcBinding, driver.Event{Kind: driver.TurnEnded, TurnID: op1.NativeReceipt, Text: "aborted"}))
	snap = w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.QueuePaused && len(s.Meta.PendingOperations) == 1 && s.Meta.PendingOperations[0].OperationID == "op-queued"
	})
	require.That(t, snap.Meta.Actions.Handoff, snap.Meta.Actions)

	// Preparing a handoff draft succeeds while leaving op-queued untouched on the source session.
	draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session:       h,
		TargetBackend: "dst",
	})
	require.That(t, strings.Contains(draft.Text, "first turn") && !strings.Contains(draft.Text, "queued stay"), draft.Text)
	require.That(t, dst.Counts().Opened == 0 && dst.Counts().NativeSends == 0, dst.Counts())

	after := w.snapshot(h)
	require.That(t, after.Meta.QueuePaused && len(after.Meta.PendingOperations) == 1 && after.Meta.PendingOperations[0].OperationID == "op-queued" && after.Meta.PendingOperations[0].State == "queued", after.Meta)
}

func TestExplicitHandoffRejections(t *testing.T) {
	t.Run("validation_empty_and_stale_target", func(t *testing.T) {
		cwd, src, dst, _, w, routes := explicitHandoffFakes(t, []string{"hello"}, nil)
		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			CreationID: "create-empty",
			Cwd:        cwd,
			RouteID:    routes["src-1"],
		})
		h := opened.Session.Session
		snap := w.snapshot(h)

		// Same backend rejected with bad_request.
		err := w.wait(w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session:       h,
			TargetBackend: "src",
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeBadRequest, err)

		// Unknown target backend rejected with handoff_target_unavailable.
		err = w.wait(w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session:       h,
			TargetBackend: "nonexistent",
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffTargetUnavailable, err)

		// Empty history rejected with handoff_empty.
		err = w.wait(w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session:       h,
			TargetBackend: "dst",
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffEmpty, err)

		// Stale ActionTarget rejected with stale_binding.
		err = w.wait(w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session:       h,
			TargetBackend: "dst",
			Target: &proto.ActionTarget{
				BindingEpoch:     snap.Meta.BindingEpoch + 99,
				Phase:            snap.Meta.Phase,
				SelectionVersion: snap.Meta.SelectionVersion,
			},
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "stale_binding", err)
		require.That(t, src.Counts().NativeSends == 0 && dst.Counts().Opened == 0, src.Counts(), dst.Counts())
	})

	t.Run("budget_exceeded", func(t *testing.T) {
		cwd, src, dst, _, w, routes := explicitHandoffFakes(t, []string{"first task"}, func(cfg *daemon.Config, _, _ *drivertest.Config) {
			cfg.HandoffBytes = 64
		})
		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			CreationID: "create-budget",
			Cwd:        cwd,
			RouteID:    routes["src-1"],
		})
		h := opened.Session.Session
		v := w.snapshot(h).Meta.SelectionVersion
		op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  h,
			OperationID:              "op-b",
			RouteID:                  routes["src-1"],
			ExpectedSelectionVersion: &v,
			Intent:                   "next",
			Text:                     "first task",
		})
		srcBinding := <-src.opened
		require.NoError(t, src.Emit(srcBinding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
		w.waitCompleted(t, &op, "op-b", 3*time.Second, "turn completes")

		err := w.wait(w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session:       h,
			TargetBackend: "dst",
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffBudget, err)
		require.That(t, dst.Counts().Opened == 0, dst.Counts())
	})

	t.Run("idle_proof_failure_rejects_cold_handoff", func(t *testing.T) {
		cwd, src, dst, _, w, routes := explicitHandoffFakes(t, []string{"cold prompt"}, func(_ *daemon.Config, srcCfg, _ *drivertest.Config) {
			srcCfg.IdleProofError = errors.New("busy externally")
		})
		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			CreationID: "create-cold-fail",
			Cwd:        cwd,
			RouteID:    routes["src-1"],
		})
		h := opened.Session.Session
		v := w.snapshot(h).Meta.SelectionVersion
		op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  h,
			OperationID:              "op-cold",
			RouteID:                  routes["src-1"],
			ExpectedSelectionVersion: &v,
			Intent:                   "next",
			Text:                     "cold prompt",
		})
		srcBinding := <-src.opened
		require.NoError(t, src.Emit(srcBinding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
		w.waitCompleted(t, &op, "op-cold", 3*time.Second, "turn completes")
		w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })

		err := w.wait(w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session:       h,
			TargetBackend: "dst",
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffUnverified, err)
		require.That(t, dst.Counts().Opened == 0, dst.Counts())
	})
}
