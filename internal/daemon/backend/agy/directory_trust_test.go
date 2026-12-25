//go:build unix

package agy_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectoryTrustRequiresRegisteredOwner(t *testing.T) {
	d, _, _ := newTestDriver(t)
	wrapper := struct{ *agy.Driver }{d}
	require.That(t, d.DirectoryTrustScope(d) == "agy", "native driver did not opt into agy scope")
	require.That(t, wrapper.DirectoryTrustScope(wrapper) == "", "wrapper inherited directory trust scope")
	var nilDriver *agy.Driver
	require.That(t, nilDriver.DirectoryTrustScope(nilDriver) == "", "nil driver opted in")
	// AGY must NOT implement legacy top-level SupportsDirectoryTrust, so
	// existing top-level trustedDirectories / trustAll can never cover AGY.
	_, isLegacy := any(d).(interface{ SupportsDirectoryTrust(driver.Driver) bool })
	require.That(t, !isLegacy, "agy driver must use scoped directory trust, not legacy top-level trust")
}

func TestApproveOnceRefusesUntrustedStorageRoot(t *testing.T) {
	d, root, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()

	sub, err := b.(driver.RequestRunner).StartRequest(ctx, driver.Input{OperationID: "op-scope", Text: "perm:run_command"}, nil)
	require.NoError(t, err)
	ev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
	require.That(t, ev.Dialog != nil && ev.Dialog.CanApproveOnce, ev)

	// Make the storage root group-writable so Scope().Check fails closed.
	require.NoError(t, os.Chmod(root, 0o777))
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })

	err = b.(driver.Responder).Answer(ctx, driver.Answer{
		Source:      b.Source(),
		ID:          ev.Dialog.ID,
		OperationID: ev.OperationID,
		ItemID:      ev.ItemID,
		ApproveOnce: true,
	})
	require.That(t, errors.Is(err, driver.ErrAnswerNotWritten), err)

	// Cancelling the pending permission still works even while root is untrusted.
	require.NoError(t, b.(driver.Responder).Answer(ctx, driver.Answer{
		Source:      b.Source(),
		ID:          ev.Dialog.ID,
		OperationID: ev.OperationID,
		ItemID:      ev.ItemID,
		Cancelled:   true,
	}))
	out := <-sub.Done
	require.That(t, out.State == driver.Accepted, out)
}

func readTraceRecords(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &rec))
		out = append(out, rec)
	}
	return out
}

func TestPermissionLifecycleGatesPrePromptPostCancelAndPostEnd(t *testing.T) {
	traceFile := filepath.Join(t.TempDir(), "lifecycle-trace.jsonl")
	t.Setenv("FAKE_AGY_TRACE_FILE", traceFile)
	t.Setenv("FAKE_AGY_PERM_DURING_SET_CONFIG", "1")

	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	rr := b.(driver.RequestRunner)
	stopper := b.(driver.TargetedStopper)

	// 1. Permission arriving during set_config_option (before session/prompt write)
	// must be cancelled at source and must never emit ApprovalRequested.
	sub1, err := rr.StartRequest(ctx, driver.Input{
		OperationID: "op-pre-prompt",
		Provider:    "antigravity",
		Model:       "gemini-4-flash",
		Thinking:    "low",
		Text:        "after-config",
	}, nil)
	require.NoError(t, err)
	require.That(t, sub1.State == driver.RequestPending, sub1.State)
	out1 := <-sub1.Done
	require.That(t, out1.State == driver.Accepted && out1.Outcome == driver.TurnCompleted, out1)

	// 2. Permission arriving after StopOperation (session/cancel sent) before
	// session/prompt returns must be cancelled at source and never prompt.
	sub2, err := rr.StartRequest(ctx, driver.Input{
		OperationID: "op-post-cancel",
		Text:        "perm-after-cancel:now",
	}, nil)
	require.NoError(t, err)
	waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool {
		if e.Kind == driver.ApprovalRequested {
			t.Fatalf("unexpected ApprovalRequested before cancel: %+v", e)
		}
		return e.Kind == driver.MessageUpdated && e.OperationID == "op-post-cancel"
	})
	require.NoError(t, stopper.StopOperation(ctx, "op-post-cancel", ""))
	out2 := <-sub2.Done
	require.That(t, out2.State == driver.Accepted && out2.Outcome == driver.TurnInterrupted, out2)

	// 3. Permission emitted after prompt end must be cancelled at source.
	sub3, err := rr.StartRequest(ctx, driver.Input{
		OperationID: "op-post-end",
		Text:        "perm-after-end",
	}, nil)
	require.NoError(t, err)
	out3 := <-sub3.Done
	require.That(t, out3.State == driver.Accepted && out3.Outcome == driver.TurnCompleted, out3)

	// Wait for fake ACP's post-end worker thread to record the native reply before closing.
	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
		var sawPostEnd bool
		for _, r := range readTraceRecords(t, traceFile) {
			if r["event"] == "perm_reply" && r["toolCallId"] == "perm-post-end" {
				sawPostEnd = true
				break
			}
		}
		if sawPostEnd {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Drain buffered events and verify no ApprovalRequested was ever emitted.
	for {
		select {
		case ev := <-b.Events():
			if ev.Kind == driver.ApprovalRequested {
				t.Fatalf("unexpected ApprovalRequested during gated lifecycle: %+v", ev)
			}
		default:
			goto checked
		}
	}
checked:
	require.NoError(t, b.Close())
	recs := readTraceRecords(t, traceFile)
	got := map[string]string{}
	counts := map[string]int{}
	for _, r := range recs {
		if r["event"] == "perm_reply" {
			id, _ := r["toolCallId"].(string)
			outcome, _ := r["outcome"].(string)
			optID, _ := r["optionId"].(string)
			got[id] = outcome + ":" + optID
			counts[id]++
		}
	}
	for _, id := range []string{"perm-pre-prompt", "perm-post-cancel", "perm-post-end"} {
		require.Thatf(t, counts[id] == 1 && got[id] == "cancelled:", "%s: count=%d reply=%q recs=%v", id, counts[id], got[id], recs)
	}
}

func TestPermissionStrictIdentityValidation(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	rr := b.(driver.RequestRunner)
	resp := b.(driver.Responder)

	// Requests that MUST be cancelled at source (never shown or auto-approved):
	// - allow_once and allow_always sharing the same optionId
	// - missing sessionId
	// - wrong sessionId
	for _, tc := range []struct{ op, prompt string }{
		{"op-dup-allow", "perm-dup-opt-id"},
		{"op-missing-sid", "perm-missing-session"},
		{"op-wrong-sid", "perm-wrong-session"},
	} {
		sub, err := rr.StartRequest(ctx, driver.Input{OperationID: tc.op, Text: tc.prompt}, nil)
		require.NoError(t, err)
		out := <-sub.Done
		require.That(t, out.State == driver.Accepted && out.Outcome == driver.TurnCompleted, tc.op, out)
		h, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
		require.NoError(t, err)
		require.Thatf(t, h.Records[len(h.Records)-1].Text == "perm-result:cancelled:", "%s: got %q want cancelled", tc.op, h.Records[len(h.Records)-1].Text)
	}

	// Requests that MUST fall back to manual approval (CanApproveOnce=false)
	// and reject ApproveOnce without consuming the pending dialog:
	// - colliding reject_once / reject_always optionId
	// - unknown option kind
	// - missing toolCallId
	for _, tc := range []struct{ op, prompt string }{
		{"op-dup-rej", "perm-dup-reject-id"},
		{"op-unknown-kind", "perm-unknown-kind"},
		{"op-no-toolid", "perm-missing-tool-id"},
	} {
		sub, err := rr.StartRequest(ctx, driver.Input{OperationID: tc.op, Text: tc.prompt}, nil)
		require.NoError(t, err)
		ev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
		require.Thatf(t, ev.Dialog != nil && !ev.Dialog.CanApproveOnce, "%s: expected CanApproveOnce=false, got %+v", tc.op, ev.Dialog)
		err = resp.Answer(ctx, driver.Answer{
			Source:      b.Source(),
			ID:          ev.Dialog.ID,
			OperationID: ev.OperationID,
			ItemID:      ev.ItemID,
			ApproveOnce: true,
		})
		require.That(t, errors.Is(err, driver.ErrAnswerNotWritten), tc.op, err)
		allow := "Allow once"
		require.NoError(t, resp.Answer(ctx, driver.Answer{
			Source:      b.Source(),
			ID:          ev.Dialog.ID,
			OperationID: ev.OperationID,
			ItemID:      ev.ItemID,
			Value:       &allow,
		}))
		out := <-sub.Done
		require.That(t, out.State == driver.Accepted && out.Outcome == driver.TurnCompleted, tc.op, out)
		h, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
		require.NoError(t, err)
		require.Thatf(t, h.Records[len(h.Records)-1].Text == "perm-result:selected:opt-allow-once", "%s: got %q", tc.op, h.Records[len(h.Records)-1].Text)
	}
}

func TestPermissionCancelAndAnswerWriteRace(t *testing.T) {
	traceFile := filepath.Join(t.TempDir(), "race-trace.jsonl")
	t.Setenv("FAKE_AGY_TRACE_FILE", traceFile)

	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	rr := b.(driver.RequestRunner)
	resp := b.(driver.Responder)
	stopper := b.(driver.TargetedStopper)

	// Race ApproveOnce against StopOperation across several rounds: every request
	// must produce exactly one native reply (either selected:opt-allow-once or
	// cancelled:), never double replies and never allow_always.
	for i := range 5 {
		opID := "op-race-" + string(rune('a'+i))
		sub, err := rr.StartRequest(ctx, driver.Input{OperationID: opID, Text: "perm:run_command"}, nil)
		require.NoError(t, err)
		ev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool {
			return e.Kind == driver.ApprovalRequested && e.OperationID == opID
		})
		ans := driver.Answer{
			Source:      b.Source(),
			ID:          ev.Dialog.ID,
			OperationID: ev.OperationID,
			ItemID:      ev.ItemID,
			ApproveOnce: true,
		}
		errCh := make(chan error, 2)
		go func() { errCh <- resp.Answer(ctx, ans) }()
		go func() { errCh <- stopper.StopOperation(ctx, opID, "") }()
		for range 2 {
			err := <-errCh
			if err != nil && !errors.Is(err, driver.ErrNotFound) && !errors.Is(err, driver.ErrBusy) {
				t.Fatalf("round %d unexpected error: %v", i, err)
			}
		}
		out := <-sub.Done
		require.That(t, out.State == driver.Accepted, i, out)
		// Once cancelled/completed, a late ApproveOnce for the old dialog must be rejected.
		lateErr := resp.Answer(ctx, ans)
		require.That(t, errors.Is(lateErr, driver.ErrNotFound), i, lateErr)
	}

	require.NoError(t, b.Close())
	recs := readTraceRecords(t, traceFile)
	replies := 0
	for _, r := range recs {
		if r["event"] != "perm_reply" {
			continue
		}
		replies++
		outcome, _ := r["outcome"].(string)
		optID, _ := r["optionId"].(string)
		valid := (outcome == "cancelled" && optID == "") || (outcome == "selected" && optID == "opt-allow-once")
		require.Thatf(t, valid, "invalid native race reply: %+v", r)
	}
	require.Thatf(t, replies == 5, "expected exactly 5 native replies, got %d", replies)
}
