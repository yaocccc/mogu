//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

func TestCrossInstanceLocalRouteFalseReturnsHandoffRequired(t *testing.T) {
	cwd, src, dst, _, w, routes := explicitHandoffFakes(t, []string{"seed prompt"}, nil)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "create-r9",
		Cwd:        cwd,
		RouteID:    routes["src-1"],
	})
	h := opened.Session.Session
	snap := w.snapshot(h)
	v := snap.Meta.SelectionVersion

	first := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-r9-first",
		RouteID:                  routes["src-1"],
		ExpectedSelectionVersion: &v,
		Intent:                   "next",
		Text:                     "seed prompt",
	})
	srcBinding := <-src.opened
	require.NoError(t, src.Emit(srcBinding, driver.Event{Kind: driver.TurnEnded, TurnID: first.NativeReceipt}))
	w.waitCompleted(t, &first, "op-r9-first", 3*time.Second, "seed turn completes")

	snap = w.snapshot(h)
	v = snap.Meta.SelectionVersion

	// Cross-instance submission with localRoute omitted/false must return handoff_required
	// rather than selection_conflict (both with matching and stale selection versions).
	for _, ver := range []uint64{v, v + 99} {
		ver := ver
		err := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  h,
			OperationID:              "op-r9-cross-" + string(rune('a'+ver%26)),
			RouteID:                  routes["dst-1"],
			ExpectedSelectionVersion: &ver,
			Intent:                   "next",
			Text:                     "cross without localRoute",
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffRequired, "expected handoff_required for cross-instance submit", err)
	}
	require.That(t, dst.Counts().Opened == 0 && dst.Counts().NativeSends == 0, dst.Counts())

	// Same-instance version or route mismatch with localRoute=false still returns selection_conflict.
	err := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-r9-same-route-mismatch",
		RouteID:                  routes["src-2"],
		ExpectedSelectionVersion: &v,
		Intent:                   "next",
		Text:                     "same instance wrong shared route",
	}), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "selection_conflict", err)

	stale := v + 5
	err = w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-r9-same-stale-ver",
		RouteID:                  routes["src-1"],
		ExpectedSelectionVersion: &stale,
		Intent:                   "next",
		Text:                     "same instance stale version",
	}), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "selection_conflict", err)

	// Switching same-instance model bumps selection version, yet replaying the original
	// operationId still returns its original receipt before any conflict/handoff check.
	callResult[proto.SelectionResult](w, proto.MethodSessionSelectRoute, proto.SelectRouteParams{
		Session:                  h,
		RouteID:                  routes["src-2"],
		ExpectedSelectionVersion: &v,
	})
	replay := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  h,
		OperationID:              "op-r9-first",
		RouteID:                  routes["src-1"],
		ExpectedSelectionVersion: &v,
		Intent:                   "next",
		Text:                     "seed prompt",
	})
	require.That(t, replay.OperationID == "op-r9-first" && replay.State == "completed", replay)
}

func TestColdHandoffRejectsChangedNativeCWD(t *testing.T) {
	t.Run("codex", func(t *testing.T) {
		e := queueEdgeFixture(t)
		s := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd:        e.root,
			CreationID: "create-cx-r4",
			RouteID:    e.cx,
		}).Session
		e.submit(s.Session, e.cx, "cx-turn", "codex source task", s.SelectionVersion, "accepted")
		e.await(t, "cx-turn", "completed")
		e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: s.Session}, nil)
		e.w.until(s.Session, 3*time.Second, func(snap proto.Snapshot) bool {
			return snap.Meta.Phase == proto.PhaseCold
		})

		// Keep native thread ID unchanged on disk, mutate only its cwd.
		matches, err := filepath.Glob(filepath.Join(e.cxHome, "fixture-threads", "*.json"))
		require.NoError(t, err)
		require.That(t, len(matches) == 1, matches)
		raw, err := os.ReadFile(matches[0])
		require.NoError(t, err)
		var thread map[string]any
		require.NoError(t, json.Unmarshal(raw, &thread))
		otherDir := t.TempDir()
		thread["cwd"] = otherDir
		updated, err := json.Marshal(thread)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(matches[0], updated, 0600))

		rpcErr := e.w.wait(e.w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session:       s.Session,
			TargetBackend: "pi",
		}), nil)
		require.That(t, rpcErr != nil && rpcErr.Code == proto.CodeUnavailable && rpcErr.Reason == "cwd_changed", "expected cwd_changed rejection for cold codex handoff", rpcErr)
	})

	t.Run("pi", func(t *testing.T) {
		e := queueEdgeFixture(t)
		m := e.warmPi(t, "pi-turn", "pi source task")
		e.await(t, "pi-create", "bound")
		e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session}, nil)
		snap := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Phase == proto.PhaseCold && s.Meta.File != ""
		})

		otherDir := t.TempDir()
		raw, err := os.ReadFile(snap.Meta.File)
		require.NoError(t, err)
		oldCWD, err := json.Marshal(e.root)
		require.NoError(t, err)
		newCWD, err := json.Marshal(otherDir)
		require.NoError(t, err)
		mutated := strings.Replace(string(raw), string(oldCWD), string(newCWD), 1)
		require.That(t, mutated != string(raw), "failed to replace pi header cwd")
		require.NoError(t, os.WriteFile(snap.Meta.File, []byte(mutated), 0600))

		rpcErr := e.w.wait(e.w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session:       m.Session,
			TargetBackend: "cx",
		}), nil)
		require.That(t, rpcErr != nil && rpcErr.Code == proto.CodeUnavailable && rpcErr.Reason == "cwd_changed", "expected cwd_changed rejection for cold pi handoff", rpcErr)
	})
}

type gatedHandoffFake struct {
	*captureRouteFake
	mu        sync.Mutex
	block     bool
	entered   chan struct{}
	release   chan struct{}
	canceled  chan struct{}
	active    atomic.Int32
	maxActive atomic.Int32
	calls     atomic.Int32
}

func (g *gatedHandoffFake) setGate(entered, release, canceled chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.block = entered != nil || release != nil
	g.entered, g.release, g.canceled = entered, release, canceled
}

func (g *gatedHandoffFake) ReadHistory(ctx context.Context, key driver.NativeKey, span driver.Span) (driver.History, error) {
	g.mu.Lock()
	block, entered, release, canceled := g.block, g.entered, g.release, g.canceled
	g.mu.Unlock()
	if block {
		g.calls.Add(1)
		cur := g.active.Add(1)
		for {
			prev := g.maxActive.Load()
			if cur <= prev || g.maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer g.active.Add(-1)
		if entered != nil {
			select {
			case entered <- struct{}{}:
			default:
			}
		}
		if release != nil {
			select {
			case <-release:
			case <-ctx.Done():
				if canceled != nil {
					select {
					case canceled <- struct{}{}:
					default:
					}
				}
				return driver.History{}, ctx.Err()
			}
		}
	}
	return g.captureRouteFake.ReadHistory(ctx, key, span)
}

func TestColdHandoffBoundedConcurrencyAndCancellation(t *testing.T) {
	t.Run("codex_rejects_concurrent_previews_with_busy", func(t *testing.T) {
		e := queueEdgeFixture(t)
		// Name the native thread so background auto-title does not issue unrelated thread/read calls.
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"nativeName": "named"})
		s := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd:        e.root,
			CreationID: "create-cx-r5",
			RouteID:    e.cx,
		}).Session
		e.submit(s.Session, e.cx, "cx-turn", "codex concurrent handoff", s.SelectionVersion, "accepted")
		e.await(t, "cx-turn", "completed")
		e.stop()
		restartEdge(t, &e)
		cold := coldEdge(t, e, s.LogicalID)
		require.That(t, cold.Phase == proto.PhaseCold && cold.Actions.Handoff, cold)

		before := e.cxCount(t, "thread/read")
		gate := filepath.Join(e.cxHome, "hold-read")
		require.NoError(t, os.WriteFile(gate, nil, 0600))
		t.Cleanup(func() { _ = os.Remove(gate) })
		const n = 8
		ids := make([]uint64, n)
		for i := range n {
			ids[i] = e.w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{
				Session:       cold.Session,
				TargetBackend: "pi",
			})
		}
		// Requests 2..8 must be rejected immediately with handoff_busy while request 1 is gated.
		for i := 1; i < n; i++ {
			err := e.w.wait(ids[i], nil)
			require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.HandoffBusy, i, err)
		}
		waitFor(t, 3*time.Second, "first cold thread/read entered", func() bool {
			return e.cxCount(t, "thread/read") > before
		})
		require.NoError(t, os.Remove(gate))
		var first proto.SessionHandoffResult
		err := e.w.wait(ids[0], &first)
		require.That(t, err == nil && first.TargetBackend == "pi" && strings.Contains(first.Text, "codex concurrent handoff"), err, first)
		// Only request 1 executed a metadata read (2 thread/read calls inside 1 metadata subprocess).
		delta := e.cxCount(t, "thread/read") - before
		require.Thatf(t, delta == 2, "expected single cold metadata read (2 thread/read calls), got %d", delta)
	})

	t.Run("single_request_cancel_and_server_bound", func(t *testing.T) {
		cwd := t.TempDir()
		srcInner := &captureRouteFake{
			Fake: drivertest.New(drivertest.Config{
				Namespace:     "src",
				PublicHistory: []string{"cold context"},
				Models:        []driver.Model{{Provider: "p", ID: "src-1", Name: "Source 1"}},
			}),
			opened: make(chan driver.Binding, 16),
		}
		src := &gatedHandoffFake{captureRouteFake: srcInner}
		dst := &captureRouteFake{
			Fake: drivertest.New(drivertest.Config{
				Namespace: "dst",
				Models:    []driver.Model{{Provider: "p", ID: "dst-1", Name: "Dest 1"}},
			}),
			opened: make(chan driver.Binding, 4),
		}
		reg, err := driver.NewRegistry(
			driver.Instance{ID: "src", Kind: "fake", Label: "Source", Health: driver.Ready, Driver: src},
			driver.Instance{ID: "dst", Kind: "fake", Label: "Destination", Health: driver.Ready, Driver: dst},
		)
		require.NoError(t, err)
		f, srv := recoveryDaemon(t, daemon.Config{
			Token:       "secret",
			Cwd:         cwd,
			StateDir:    cwd + "/state",
			Backends:    reg,
			NoPlanUsage: true,
		})
		w := recoveryPeer(t, f)
		t.Cleanup(func() { _ = w.c.CloseNow() })
		preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		srcRoute := routeIDFor(preview, "src", "src-1")
		require.That(t, srcRoute != "", preview)

		makeCold := func(tag string) string {
			opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
				CreationID: "create-" + tag,
				Cwd:        cwd,
				RouteID:    srcRoute,
			})
			h := opened.Session.Session
			v := w.snapshot(h).Meta.SelectionVersion
			op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
				Session:                  h,
				OperationID:              "op-" + tag,
				RouteID:                  srcRoute,
				ExpectedSelectionVersion: &v,
				Intent:                   "next",
				Text:                     "cold context",
			})
			b := <-src.opened
			require.NoError(t, src.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
			w.waitCompleted(t, &op, "op-"+tag, 3*time.Second, "turn completes")
			w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
			w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
			return h
		}

		// 1. Single-session mutual exclusion: 1st request runs, concurrent 2..8 return handoff_busy.
		h0 := makeCold("s0")
		entered := make(chan struct{}, 16)
		release := make(chan struct{})
		src.setGate(entered, release, nil)
		ids := make([]uint64, 8)
		for i := range ids {
			ids[i] = w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h0, TargetBackend: "dst"})
		}
		<-entered
		for i := 1; i < len(ids); i++ {
			rpcErr := w.wait(ids[i], nil)
			require.That(t, rpcErr != nil && rpcErr.Code == proto.CodeUnavailable && rpcErr.Reason == proto.HandoffBusy, i, rpcErr)
		}
		require.Thatf(t, src.calls.Load() == 1 && src.maxActive.Load() == 1, "expected 1 active read, got calls=%d maxActive=%d", src.calls.Load(), src.maxActive.Load())
		close(release)
		var res proto.SessionHandoffResult
		rpcErr := w.wait(ids[0], &res)
		require.That(t, rpcErr == nil && strings.Contains(res.Text, "cold context"), rpcErr, res)
		src.setGate(nil, nil, nil)

		// 2. Requester disconnect cancels the in-flight cold read and frees the session for subsequent requests.
		p2 := recoveryPeer(t, f)
		entered = make(chan struct{}, 4)
		release = make(chan struct{})
		canceled := make(chan struct{}, 4)
		src.setGate(entered, release, canceled)
		p2.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h0, TargetBackend: "dst"})
		<-entered
		_ = p2.c.CloseNow()
		select {
		case <-canceled:
		case <-time.After(3 * time.Second):
			t.Fatal("cold handoff read was not canceled when requester disconnected")
		}
		waitFor(t, 2*time.Second, "active handoff reads drain to 0", func() bool { return src.active.Load() == 0 })
		src.setGate(nil, nil, nil)
		// Session slot must be released so a later request succeeds.
		afterDisconnect := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h0, TargetBackend: "dst"})
		require.That(t, strings.Contains(afterDisconnect.Text, "cold context"), afterDisconnect)

		// 3. Server-wide concurrency across 6 distinct cold sessions stays bounded (<=4).
		sessions := make([]string, 6)
		sessions[0] = h0
		for i := 1; i < len(sessions); i++ {
			sessions[i] = makeCold("s" + string(rune('0'+i)))
		}
		src.maxActive.Store(0)
		src.calls.Store(0)
		entered = make(chan struct{}, 16)
		release = make(chan struct{})
		src.setGate(entered, release, nil)
		multi := make([]uint64, len(sessions))
		for i, h := range sessions {
			multi[i] = w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h, TargetBackend: "dst"})
		}
		for range 4 {
			<-entered
		}
		time.Sleep(50 * time.Millisecond)
		require.Thatf(t, src.maxActive.Load() <= 4 && src.active.Load() <= 4, "server handoff concurrency exceeded bound: active=%d maxActive=%d", src.active.Load(), src.maxActive.Load())
		close(release)
		for _, id := range multi {
			var res proto.SessionHandoffResult
			err := w.wait(id, &res)
			require.That(t, err == nil && strings.Contains(res.Text, "cold context"), err, res)
		}
		waitFor(t, 2*time.Second, "all bounded handoff reads released", func() bool { return src.active.Load() == 0 })
		src.setGate(nil, nil, nil)

		// 4. Session/server exit while a cold handoff read is in flight cancels the read and drains resources.
		entered = make(chan struct{}, 4)
		release = make(chan struct{})
		canceled = make(chan struct{}, 4)
		src.setGate(entered, release, canceled)
		w.send(proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h0, TargetBackend: "dst"})
		<-entered
		closed := make(chan struct{})
		go func() {
			srv()
			close(closed)
		}()
		select {
		case <-canceled:
		case <-time.After(3 * time.Second):
			t.Fatal("in-flight handoff read was not canceled on server/session exit")
		}
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Fatal("server close hung waiting on in-flight handoff read")
		}
		require.That(t, src.active.Load() == 0, src.active.Load())
		src.setGate(nil, nil, nil)
	})
}
