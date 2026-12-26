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
	t.Parallel()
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
	t.Parallel()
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

	ans := driver.Answer{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID, ApproveOnce: true}
	require.That(t, errors.Is(b.(driver.Responder).Answer(ctx, ans), driver.ErrAnswerNotWritten), "expected untrusted root refusal")

	// Cancelling the pending permission still works even while root is untrusted.
	ans.ApproveOnce, ans.Cancelled = false, true
	require.NoError(t, b.(driver.Responder).Answer(ctx, ans))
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

func waitTraceEvent(t *testing.T, path string, pred func(map[string]any) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range readTraceRecords(t, path) {
			if pred(r) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for trace record in %s", path)
}

func TestPermissionLifecycleGatesPrePromptPostCancelAndPostEnd(t *testing.T) {
	// Verify both blocking and non-blocking (Scene A: large rawInput queued while
	// set_config_option returns immediately) pre-prompt permissions, plus
	// post-cancel and post-end permissions.
	for _, preMode := range []string{"1", "nonblocking"} {
		t.Run("preMode="+preMode, func(t *testing.T) {
			traceFile := filepath.Join(t.TempDir(), "lifecycle-trace.jsonl")
			t.Setenv("FAKE_AGY_TRACE_FILE", traceFile)
			t.Setenv("FAKE_AGY_PERM_DURING_SET_CONFIG", preMode)

			d, _, cwd := newTestDriver(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
			require.NoError(t, err)
			defer b.Close()
			rr := b.(driver.RequestRunner)
			stopper := b.(driver.TargetedStopper)

			// 1. Permission arriving during set_config_option (before session/prompt write).
			sub1, err := rr.StartRequest(ctx, driver.Input{
				OperationID: "op-pre-prompt", Provider: "antigravity", Model: "gemini-4-flash", Thinking: "low", Text: "after-config",
			}, nil)
			require.NoError(t, err)
			out1 := <-sub1.Done
			require.That(t, out1.State == driver.Accepted && out1.Outcome == driver.TurnCompleted, out1)
			waitTraceEvent(t, traceFile, func(r map[string]any) bool {
				return r["event"] == "rev_reply" && r["toolCallId"] == "perm-pre-prompt"
			})

			// 2. Permission arriving after StopOperation (session/cancel sent) before prompt ends.
			sub2, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-post-cancel", Text: "perm-after-cancel:now"}, nil)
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

			// 3. Permission emitted after session/prompt end_turn.
			sub3, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-post-end", Text: "perm-after-end"}, nil)
			require.NoError(t, err)
			out3 := <-sub3.Done
			require.That(t, out3.State == driver.Accepted && out3.Outcome == driver.TurnCompleted, out3)
			waitTraceEvent(t, traceFile, func(r map[string]any) bool {
				return r["event"] == "rev_reply" && r["toolCallId"] == "perm-post-end"
			})

			for {
				select {
				case ev := <-b.Events():
					require.Thatf(t, ev.Kind != driver.ApprovalRequested, "unexpected ApprovalRequested: %+v", ev)
				default:
					goto drained
				}
			}
		drained:
			require.NoError(t, b.Close())
			recs := readTraceRecords(t, traceFile)
			got := map[string][]string{}
			for _, r := range recs {
				if r["event"] != "rev_reply" {
					continue
				}
				require.That(t, r["duplicate"] == false, "duplicate raw wire reply", r)
				id, _ := r["toolCallId"].(string)
				outcome, _ := r["outcome"].(string)
				optID, _ := r["optionId"].(string)
				got[id] = append(got[id], outcome+":"+optID)
			}
			for _, id := range []string{"perm-pre-prompt", "perm-post-cancel", "perm-post-end"} {
				require.Thatf(t, len(got[id]) == 1 && got[id][0] == "cancelled:", "%s: got=%v", id, got[id])
			}
		})
	}
}

func TestPermissionStrictIdentityValidation(t *testing.T) {
	t.Parallel()
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	rr, resp := b.(driver.RequestRunner), b.(driver.Responder)

	lastText := func() string {
		h, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
		require.NoError(t, err)
		return h.Records[len(h.Records)-1].Text
	}

	// Table: cases cancelled at source (colliding allow_once/allow_always ID,
	// missing or wrong sessionId) vs manual-only fallback (CanApproveOnce=false).
	for _, tc := range []struct {
		op, prompt string
		cancelOnly bool
	}{
		{"op-dup-allow", "perm-dup-opt-id", true},
		{"op-missing-sid", "perm-missing-session", true},
		{"op-wrong-sid", "perm-wrong-session", true},
		{"op-dup-rej", "perm-dup-reject-id", false},
		{"op-unknown-kind", "perm-unknown-kind", false},
		{"op-no-toolid", "perm-missing-tool-id", false},
	} {
		sub, err := rr.StartRequest(ctx, driver.Input{OperationID: tc.op, Text: tc.prompt}, nil)
		require.NoError(t, err)
		if !tc.cancelOnly {
			ev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
			require.Thatf(t, ev.Dialog != nil && !ev.Dialog.CanApproveOnce, "%s: expected CanApproveOnce=false", tc.op)
			ans := driver.Answer{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID, ApproveOnce: true}
			require.That(t, errors.Is(resp.Answer(ctx, ans), driver.ErrAnswerNotWritten), tc.op)
			allow := "Allow once"
			ans.ApproveOnce, ans.Value = false, &allow
			require.NoError(t, resp.Answer(ctx, ans))
		}
		out := <-sub.Done
		require.That(t, out.State == driver.Accepted && out.Outcome == driver.TurnCompleted, tc.op, out)
		want := "perm-result:selected:opt-allow-once"
		if tc.cancelOnly {
			want = "perm-result:cancelled:"
		}
		require.Thatf(t, lastText() == want, "%s: got %q want %q", tc.op, lastText(), want)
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
	rr, resp, stopper := b.(driver.RequestRunner), b.(driver.Responder), b.(driver.TargetedStopper)

	// Race ApproveOnce against StopOperation across several rounds: every request
	// must produce exactly one raw wire reply (zero duplicates), never allow_always,
	// and never a selected approval arriving after that turn's session/cancel.
	for i := range 5 {
		opID := "op-race-" + string(rune('a'+i))
		sub, err := rr.StartRequest(ctx, driver.Input{OperationID: opID, Text: "perm:run_command"}, nil)
		require.NoError(t, err)
		ev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool {
			return e.Kind == driver.ApprovalRequested && e.OperationID == opID
		})
		ans := driver.Answer{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID, ApproveOnce: true}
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
		require.That(t, errors.Is(resp.Answer(ctx, ans), driver.ErrNotFound), i)
	}

	require.NoError(t, b.Close())
	recs := readTraceRecords(t, traceFile)
	replies := 0
	sawCancel := false
	for _, r := range recs {
		switch r["event"] {
		case "session/prompt":
			sawCancel = false
		case "session/cancel":
			sawCancel = true
		case "rev_reply":
			require.That(t, r["duplicate"] == false, "duplicate raw wire reply", r)
			replies++
			outcome, _ := r["outcome"].(string)
			optID, _ := r["optionId"].(string)
			valid := (outcome == "cancelled" && optID == "") || (outcome == "selected" && optID == "opt-allow-once")
			require.Thatf(t, valid, "invalid native race reply: %+v", r)
			require.Thatf(t, !(sawCancel && outcome == "selected"), "selected reply written after session/cancel: %+v", recs)
		}
	}
	require.Thatf(t, replies == 5, "expected exactly 5 raw wire replies, got %d", replies)
}
