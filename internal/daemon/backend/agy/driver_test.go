package agy_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func newTestDriver(t *testing.T, extraArgs ...string) (*agy.Driver, string, string) {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := agy.New(agy.Config{Bin: fakeAgyBin(t), Root: root, Args: extraArgs})
	if err != nil {
		t.Fatal(err)
	}
	return d, root, cwd
}

func waitForEvent(t *testing.T, b driver.Binding, timeout time.Duration, pred func(driver.Event) bool) driver.Event {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev, ok := <-b.Events():
			if !ok {
				t.Fatal("events channel closed while waiting for event")
			}
			if pred(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for expected binding event")
		}
	}
}

func TestStartupArgs(t *testing.T) {
	got, err := agy.StartupArgs([]string{"--disable-telemetry", "--sandbox"})
	if err != nil {
		t.Fatalf("valid args failed: %v", err)
	}
	want := []string{"--disable-telemetry", "--sandbox"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}

	rejected := [][]string{
		{"--yolo"},
		{"--dangerously-skip-permissions"},
		{"--gemini-dir", "/tmp"},
		{"--app-data-dir", "x"},
		{"--model", "gemini-4-neon"},
		{"--mode", "auto"},
		{"--sandbox=true"},
		{"--process-per-session"},
		{"--agent", "custom"},
		{"positional"},
	}
	for _, args := range rejected {
		if _, err := agy.StartupArgs(args); err == nil {
			t.Errorf("expected StartupArgs(%v) to fail", args)
		}
	}
}

func TestModelsColdAndLiveRouteParity(t *testing.T) {
	d, root, cwd := newTestDriver(t)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "settings.json"), []byte(`{"model":"gemini-4-flash"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	cold, err := d.Models(ctx, cwd)
	if err != nil {
		t.Fatalf("Models: %v", err)
	}
	if len(cold) != 3 {
		t.Fatalf("expected 3 folded models, got %+v", cold)
	}
	if cold[0].ID != "gemini-4-neon" || !slices.Equal(cold[0].Thinking, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("unexpected neon model: %+v", cold[0])
	}
	if cold[1].ID != "gemini-4-flash" || !cold[1].Default || !slices.Equal(cold[1].Thinking, []string{"low", "high"}) {
		t.Fatalf("unexpected flash model: %+v", cold[1])
	}
	if cold[2].ID != "gemini-fixed" || len(cold[2].Thinking) != 0 {
		t.Fatalf("unexpected fixed model: %+v", cold[2])
	}
	if _, err := os.Stat(filepath.Join(root, "conversations")); !os.IsNotExist(err) {
		t.Fatalf("cold Models must not create conversations directory: err=%v", err)
	}

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()

	lc := b.(driver.LiveCatalog)
	var list driver.ModelList
	live, err := lc.LiveModels(ctx, &list)
	if err != nil {
		t.Fatalf("LiveModels: %v", err)
	}
	if len(live) != len(cold) || len(list.Models) != len(cold) {
		t.Fatalf("live/cold length mismatch: live=%d list=%d cold=%d", len(live), len(list.Models), len(cold))
	}
	for i := range cold {
		if !cold[i].Images || !live[i].Images {
			t.Fatalf("model %d expected Images=true: live=%+v cold=%+v", i, live[i], cold[i])
		}
		if live[i].Provider != cold[i].Provider || live[i].ID != cold[i].ID || !slices.Equal(live[i].Thinking, cold[i].Thinking) {
			t.Fatalf("model %d mismatch: live=%+v cold=%+v", i, live[i], cold[i])
		}
	}

	// Verify failure returns ErrUnavailable rather than faking models.
	t.Setenv("FAKE_AGY_MODELS_FAIL", "1")
	d2, _, _ := newTestDriver(t)
	if _, err := d2.Models(ctx, cwd); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable on models failure, got %v", err)
	}
}

func TestStartRequestStreamingToolsUsageAndTitle(t *testing.T) {
	traceFile := filepath.Join(t.TempDir(), "trace.jsonl")
	t.Setenv("FAKE_AGY_TRACE_FILE", traceFile)

	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	mcpCalled := false
	b, err := d.Open(ctx, driver.OpenRequest{
		CWD:   cwd,
		Epoch: 1,
		IssueMCP: func(askquestion.Host) (string, string, func(), error) {
			mcpCalled = true
			return "", "", func() {}, errors.New("must not be called")
		},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	if mcpCalled {
		t.Fatal("AGY v1 must never invoke IssueMCP")
	}

	rr := b.(driver.RequestRunner)
	written := make(chan struct{})
	sub, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-stream", Text: "stream"}, written)
	if err != nil || sub.State != driver.RequestPending {
		t.Fatalf("StartRequest(stream): state=%v err=%v", sub.State, err)
	}
	<-written

	checkLive := func(f *driver.LiveFrame, prompt, role string) {
		t.Helper()
		if f == nil || f.MessageCount != 2 || len(f.Items) != 2 ||
			f.Items[0].Role != "user" || f.Items[0].Text != prompt || f.Items[0].MessageIndex != 1 ||
			f.Items[1].Role != role || f.Items[1].MessageIndex != 2 {
			t.Fatalf("expected user prompt before %s, got %+v", role, f)
		}
	}
	var sawThought, sawText, sawUsage, sawTitle bool
	done := false
	var out driver.RequestOutcome
	deadline := time.After(5 * time.Second)
	for !(done && sawThought && sawText && sawUsage && sawTitle) {
		select {
		case o := <-sub.Done:
			out = o
			sub.Done = nil // Do not overwrite the verdict while draining buffered events.
			done = true
		case ev := <-b.Events():
			switch ev.Kind {
			case driver.MessageUpdated:
				if ev.OperationID != "op-stream" || ev.Live == nil || len(ev.Live.Items) == 0 {
					continue
				}
				checkLive(ev.Live, "stream", "assistant")
				it := ev.Live.Items[1]
				if strings.Contains(it.Thinking, "\x1b") || strings.Contains(it.Text, "\x1b") {
					t.Fatalf("ANSI escape leaked into live item: %+v", it)
				}
				if it.Thinking == "thinking-step" {
					sawThought = true
				}
				if it.Text == "hello world!" {
					sawText = true
				}
			case driver.StateUpdated:
				if ev.State != nil && ev.State.Stats != nil && ev.State.Stats.ContextWindow == 100000 {
					sawUsage = true
				}
			case driver.NameUpdated:
				if ev.Text == "Streamed Title" && ev.FallbackName {
					sawTitle = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out: done=%v thought=%v text=%v usage=%v title=%v", done, sawThought, sawText, sawUsage, sawTitle)
		}
	}
	if out.State != driver.Accepted || out.Outcome != driver.TurnCompleted {
		t.Fatalf("unexpected stream outcome: %+v", out)
	}

	// Tool call turn + SQLite projection check (verdict decoupled from SQLite read).
	sub2, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-tool", Text: "tool:run_command"}, nil)
	if err != nil || sub2.State != driver.RequestPending {
		t.Fatalf("StartRequest(tool): state=%v err=%v", sub2.State, err)
	}
	tool := waitForEvent(t, b, 5*time.Second, func(ev driver.Event) bool {
		return ev.Kind == driver.ToolUpdated && ev.OperationID == "op-tool"
	})
	checkLive(tool.Live, "tool:run_command", "tool")
	out2 := <-sub2.Done
	if out2.State != driver.Accepted || out2.Outcome != driver.TurnCompleted {
		t.Fatalf("unexpected tool outcome: %+v", out2)
	}
	span, err := d.ReadProjectedSpan(ctx, b.Source().Key, driver.Span{}, session.TimelinePreparation())
	if err != nil {
		t.Fatalf("ReadProjectedSpan: err=%v", err)
	}
	hasTool := false
	for _, it := range span.Items {
		if it.Role == "tool" && it.ToolName == "run_command" && it.HasResult && strings.Contains(it.Text, "tool-output-ok") {
			hasTool = true
		}
	}
	if !hasTool {
		t.Fatalf("expected persisted tool item in projected span, got %+v", span.Items)
	}

	// Verify trace recorded empty mcpServers on session/new.
	traceBytes, err := os.ReadFile(traceFile)
	if err != nil {
		t.Fatal(err)
	}
	var foundNew bool
	for _, line := range strings.Split(strings.TrimSpace(string(traceBytes)), "\n") {
		var rec struct {
			Event  string `json:"event"`
			Params struct {
				MCPServers []any `json:"mcpServers"`
			} `json:"params"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Event == "session/new" {
			foundNew = true
			if len(rec.Params.MCPServers) != 0 {
				t.Fatalf("expected empty mcpServers, got %+v", rec.Params.MCPServers)
			}
		}
	}
	if !foundNew {
		t.Fatal("missing session/new in trace")
	}
}

func TestThinkingSetterMustPreserveModel(t *testing.T) {
	t.Setenv("FAKE_AGY_THINKING_CHANGES_MODEL", "1")
	d, _, cwd := newTestDriver(t)
	b, err := d.Open(t.Context(), driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	confirmed := false
	sub, err := b.(driver.RequestRunner).StartRequest(t.Context(), driver.Input{
		Model: "gemini-4-neon", Thinking: "low", Text: "do not send",
		ConfirmSettings: func(context.Context, string) error { confirmed = true; return nil },
	}, nil)
	if !errors.Is(err, driver.ErrSettingsUnconfirmed) || sub.State != driver.RequestNotWritten || confirmed {
		t.Fatalf("model changed during thinking setter: state=%v confirmed=%v err=%v", sub.State, confirmed, err)
	}
}

func TestSettingsVerificationAndNoSilentDowngrade(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	rr := b.(driver.RequestRunner)

	// Switch to gemini-4-flash + low, check ConfirmSettings receives "low".
	confirmed := ""
	sub, err := rr.StartRequest(ctx, driver.Input{
		OperationID: "op-flash",
		Provider:    "antigravity",
		Model:       "gemini-4-flash",
		Thinking:    "low",
		Text:        "hello",
		ConfirmSettings: func(_ context.Context, thinking string) error {
			confirmed = thinking
			return nil
		},
	}, nil)
	if err != nil || sub.State != driver.RequestPending {
		t.Fatalf("StartRequest(flash/low): state=%v err=%v", sub.State, err)
	}
	out := <-sub.Done
	if out.State != driver.Accepted || out.Outcome != driver.TurnCompleted {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if confirmed != "low" {
		t.Fatalf("ConfirmSettings got %q want low", confirmed)
	}

	// Unsupported thinking level ("medium" on gemini-4-flash) must fail before write.
	subBad, err := rr.StartRequest(ctx, driver.Input{
		OperationID: "op-bad-think",
		Provider:    "antigravity",
		Model:       "gemini-4-flash",
		Thinking:    "medium",
		Text:        "should not send",
	}, nil)
	if !errors.Is(err, driver.ErrSettingsUnconfirmed) || subBad.State != driver.RequestNotWritten {
		t.Fatalf("expected ErrSettingsUnconfirmed/NotWritten, got state=%v err=%v", subBad.State, err)
	}

	// Invalid image inputs, empty prompt, steer, and speed must fail before write without mutating settings.
	for name, in := range map[string]driver.Input{
		"bad-magic": {OperationID: "op-img-magic", Text: "x", Images: []driver.Image{{MIMEType: "image/png", Data: "AA=="}}},
		"bad-mime":  {OperationID: "op-img-svg", Text: "x", Images: []driver.Image{{MIMEType: "image/svg+xml", Data: "PHN2Zy8+"}}},
		"empty":     {OperationID: "op-empty"},
		"steer":     {OperationID: "op-steer", Text: "x", Intent: "steer"},
		"speed":     {OperationID: "op-speed", Text: "x", Speed: "fast"},
	} {
		calledConfirm := false
		in.ConfirmSettings = func(context.Context, string) error { calledConfirm = true; return nil }
		s, e := rr.StartRequest(ctx, in, nil)
		if !errors.Is(e, driver.ErrUnavailable) || s.State != driver.RequestNotWritten || calledConfirm {
			t.Errorf("%s: expected ErrUnavailable/NotWritten/no-confirm, got state=%v confirm=%v err=%v", name, s.State, calledConfirm, e)
		}
	}

	// Agent silently ignoring thought_level change must be caught by readback.
	t.Setenv("FAKE_AGY_IGNORE_THINKING", "1")
	d2, _, cwd2 := newTestDriver(t)
	b2, err := d2.Open(ctx, driver.OpenRequest{CWD: cwd2, Epoch: 1})
	if err != nil {
		t.Fatalf("Open(ignore thinking): %v", err)
	}
	defer b2.Close()
	s2, err := b2.(driver.RequestRunner).StartRequest(ctx, driver.Input{
		OperationID: "op-silent",
		Provider:    "antigravity",
		Model:       "gemini-4-neon",
		Thinking:    "low", // current is "high", fake ignores change
		Text:        "must not send",
	}, nil)
	if !errors.Is(err, driver.ErrSettingsUnconfirmed) || s2.State != driver.RequestNotWritten {
		t.Fatalf("silent thinking downgrade was not caught: state=%v err=%v", s2.State, err)
	}
}

func TestPermissionsOneTimeOnlyAndReverseRejection(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	rr := b.(driver.RequestRunner)
	resp := b.(driver.Responder)

	// 1. Permission with allow_once + allow_always + reject_once + reject_always.
	sub, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-perm", Text: "perm:run_command"}, nil)
	if err != nil || sub.State != driver.RequestPending {
		t.Fatalf("StartRequest(perm): state=%v err=%v", sub.State, err)
	}
	ev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
	if ev.OperationID != "op-perm" || ev.Dialog == nil || !ev.Dialog.CanApproveOnce {
		t.Fatalf("invalid ApprovalRequested event: %+v", ev)
	}
	if !strings.HasPrefix(ev.Dialog.ID, "agy-perm-") {
		t.Fatalf("expected adapter-owned dialog token, got %q", ev.Dialog.ID)
	}
	if !slices.Equal(ev.Dialog.Options, []string{"Allow once", "Reject once"}) {
		t.Fatalf("expected only one-time options, got %v", ev.Dialog.Options)
	}
	// Combined payloads with ApproveOnce must fail without consuming the dialog.
	choice := "Allow once"
	for _, bad := range []driver.Answer{
		{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID, ApproveOnce: true, Value: &choice},
		{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID, ApproveOnce: true, Cancelled: true},
		{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID},
	} {
		if err := resp.Answer(ctx, bad); !errors.Is(err, driver.ErrAnswerNotWritten) {
			t.Fatalf("expected ErrAnswerNotWritten for invalid payload %+v, got %v", bad, err)
		}
	}
	// Stale dialog ID returns driver.ErrNotFound (not stuck uncertain).
	badOpt := "No such option"
	if err := resp.Answer(ctx, driver.Answer{
		Source:      b.Source(),
		ID:          "agy-perm-missing",
		OperationID: ev.OperationID,
		ItemID:      ev.ItemID,
		Value:       &badOpt,
	}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing dialog, got %v", err)
	}
	// Unknown option label returns ErrAnswerNotWritten and keeps dialog pending.
	if err := resp.Answer(ctx, driver.Answer{
		Source:      b.Source(),
		ID:          ev.Dialog.ID,
		OperationID: ev.OperationID,
		ItemID:      ev.ItemID,
		Value:       &badOpt,
	}); !errors.Is(err, driver.ErrAnswerNotWritten) {
		t.Fatalf("expected ErrAnswerNotWritten for unknown option, got %v", err)
	}
	// Pre-write canceled context returns ErrAnswerNotWritten and keeps dialog pending.
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	if err := resp.Answer(canceledCtx, driver.Answer{
		Source:      b.Source(),
		ID:          ev.Dialog.ID,
		OperationID: ev.OperationID,
		ItemID:      ev.ItemID,
		Value:       &choice,
	}); !errors.Is(err, driver.ErrAnswerNotWritten) {
		t.Fatalf("expected ErrAnswerNotWritten on canceled ctx, got %v", err)
	}
	// Valid retry succeeds because the pending dialog was not lost.
	if err := resp.Answer(ctx, driver.Answer{
		Source:      b.Source(),
		ID:          ev.Dialog.ID,
		OperationID: ev.OperationID,
		ItemID:      ev.ItemID,
		Value:       &choice,
	}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	ended := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalEnded })
	if ended.Dialog == nil || ended.Dialog.ID != ev.Dialog.ID {
		t.Fatalf("mismatched ApprovalEnded: %+v", ended)
	}
	out := <-sub.Done
	if out.State != driver.Accepted || out.Outcome != driver.TurnCompleted {
		t.Fatalf("perm turn failed: %+v", out)
	}
	h, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	if err != nil || len(h.Records) == 0 || h.Records[len(h.Records)-1].Text != "perm-result:selected:opt-allow-once" {
		t.Fatalf("unexpected perm history: err=%v records=%+v", err, h.Records)
	}

	// 1b. ApproveOnce sends the exact native allow_once optionId, never allow_always.
	subAuto, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-perm-auto", Text: "perm:run_command"}, nil)
	if err != nil || subAuto.State != driver.RequestPending {
		t.Fatalf("StartRequest(perm auto): state=%v err=%v", subAuto.State, err)
	}
	evAuto := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
	if !evAuto.Dialog.CanApproveOnce {
		t.Fatalf("expected CanApproveOnce=true, got %+v", evAuto.Dialog)
	}
	if err := resp.Answer(ctx, driver.Answer{
		Source:      b.Source(),
		ID:          evAuto.Dialog.ID,
		OperationID: evAuto.OperationID,
		ItemID:      evAuto.ItemID,
		ApproveOnce: true,
	}); err != nil {
		t.Fatalf("Answer(ApproveOnce): %v", err)
	}
	waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool {
		return e.Kind == driver.ApprovalEnded && e.Dialog != nil && e.Dialog.ID == evAuto.Dialog.ID
	})
	if outAuto := <-subAuto.Done; outAuto.State != driver.Accepted || outAuto.Outcome != driver.TurnCompleted {
		t.Fatalf("ApproveOnce turn failed: %+v", outAuto)
	}
	hAuto, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	if err != nil || hAuto.Records[len(hAuto.Records)-1].Text != "perm-result:selected:opt-allow-once" {
		t.Fatalf("ApproveOnce did not send allow_once: err=%v records=%+v", err, hAuto.Records)
	}

	// 1c. Multiple allow_once options and truncated option lists are ambiguous:
	// CanApproveOnce must stay false and ApproveOnce must be rejected without
	// consuming the dialog.
	for _, tc := range []struct {
		op, prompt, pick, want string
	}{
		{"op-multi", "perm-multi-allow", "Allow once (sandbox)", "perm-result:selected:opt-allow-sandbox"},
		{"op-trunc", "perm-truncated", "Allow once", "perm-result:selected:opt-allow-once"},
	} {
		s, err := rr.StartRequest(ctx, driver.Input{OperationID: tc.op, Text: tc.prompt}, nil)
		if err != nil {
			t.Fatal(err)
		}
		reqEv := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
		if reqEv.Dialog.CanApproveOnce {
			t.Fatalf("%s: expected CanApproveOnce=false, got %+v", tc.op, reqEv.Dialog)
		}
		if err := resp.Answer(ctx, driver.Answer{
			Source:      b.Source(),
			ID:          reqEv.Dialog.ID,
			OperationID: reqEv.OperationID,
			ItemID:      reqEv.ItemID,
			ApproveOnce: true,
		}); !errors.Is(err, driver.ErrAnswerNotWritten) {
			t.Fatalf("%s: expected ErrAnswerNotWritten for ApproveOnce, got %v", tc.op, err)
		}
		pick := tc.pick
		if err := resp.Answer(ctx, driver.Answer{
			Source:      b.Source(),
			ID:          reqEv.Dialog.ID,
			OperationID: reqEv.OperationID,
			ItemID:      reqEv.ItemID,
			Value:       &pick,
		}); err != nil {
			t.Fatalf("%s: manual Answer failed: %v", tc.op, err)
		}
		waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool {
			return e.Kind == driver.ApprovalEnded && e.Dialog != nil && e.Dialog.ID == reqEv.Dialog.ID
		})
		if o := <-s.Done; o.State != driver.Accepted || o.Outcome != driver.TurnCompleted {
			t.Fatalf("%s: turn failed: %+v", tc.op, o)
		}
		hist, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
		if err != nil || hist.Records[len(hist.Records)-1].Text != tc.want {
			t.Fatalf("%s: got %+v want %q", tc.op, hist.Records, tc.want)
		}
	}

	// 2. Permission offering ONLY allow_always/reject_always must be cancelled at source.
	sub2, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-always", Text: "perm-always-only"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out2 := <-sub2.Done
	if out2.State != driver.Accepted {
		t.Fatalf("always-only turn failed: %+v", out2)
	}
	h2, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	if err != nil || h2.Records[len(h2.Records)-1].Text != "perm-result:cancelled:" {
		t.Fatalf("expected source cancellation for always-only permission, got %+v", h2.Records)
	}

	// 3. Unauthorized reverse fs/read_text_file must be rejected with -32601.
	sub3, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-fs", Text: "reverse-fs"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out3 := <-sub3.Done
	if out3.State != driver.Accepted {
		t.Fatalf("reverse-fs turn failed: %+v", out3)
	}
	h3, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	if err != nil || h3.Records[len(h3.Records)-1].Text != "fs-rejected:-32601" {
		t.Fatalf("expected -32601 for fs/read_text_file, got %+v", h3.Records)
	}
}

func TestAbortCrashUnknownStopReasonAndConcurrency(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()

	// Concurrent resume of same native session must fail with ErrBusy.
	key := b.Source().Key
	if _, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Resume: &key, Epoch: 2}); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("expected ErrBusy for duplicate writer, got %v", err)
	}

	rr := b.(driver.RequestRunner)
	stopper := b.(driver.TargetedStopper)

	// Active abort via StopOperation.
	gate := filepath.Join(t.TempDir(), "never.gate")
	written := make(chan struct{})
	sub, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-abort", Text: "hold:" + gate}, written)
	if err != nil || sub.State != driver.RequestPending {
		t.Fatalf("StartRequest(hold): state=%v err=%v", sub.State, err)
	}
	<-written

	// Mismatched operation / non-empty turn must fail with ErrBusy.
	if err := stopper.StopOperation(ctx, "wrong-op", ""); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("expected ErrBusy on wrong op, got %v", err)
	}
	if err := stopper.StopOperation(ctx, "op-abort", "fake-turn"); !errors.Is(err, driver.ErrBusy) {
		t.Fatalf("expected ErrBusy on non-empty turn, got %v", err)
	}
	if err := stopper.StopOperation(ctx, "op-abort", ""); err != nil {
		t.Fatalf("StopOperation: %v", err)
	}
	out := <-sub.Done
	if out.State != driver.Accepted || out.Outcome != driver.TurnInterrupted {
		t.Fatalf("expected Accepted/TurnInterrupted, got %+v", out)
	}

	// Pre-exec rejection vs mid-exec error vs stopReason classification.
	subRej, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-rej", Text: "reject-pre"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if o := <-subRej.Done; o.State != driver.Rejected || o.Reason != "" {
		t.Fatalf("expected Rejected with empty standard reason for pre-exec -32602, got %+v", o)
	}

	subMid, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-mid", Text: "error-mid"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if o := <-subMid.Done; o.State != driver.Unknown || !errors.Is(o.Err, driver.ErrDeliveryUnknown) {
		t.Fatalf("expected Unknown for mid-exec error, got %+v", o)
	}

	for text, want := range map[string]driver.TurnOutcome{
		"stop:refusal":       driver.TurnFailed,
		"stop:max_tokens":    driver.TurnFailed,
		"stop:weird_unknown": driver.NoTurnEvidence,
	} {
		s, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-" + text, Text: text}, nil)
		if err != nil {
			t.Fatal(err)
		}
		o := <-s.Done
		if o.State != driver.Accepted || o.Outcome != want {
			t.Fatalf("%s: got state=%v outcome=%q want %q", text, o.State, o.Outcome, want)
		}
	}

	// BackgroundIdle fails closed when not_fully_idle=1.
	subBG, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-bg", Text: "bg-busy"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-subBG.Done
	if idle, err := b.(driver.BackgroundIdleChecker).BackgroundIdle(ctx); err != nil || idle {
		t.Fatalf("expected BackgroundIdle=false when not_fully_idle=1, got idle=%v err=%v", idle, err)
	}

	// Hard subprocess crash mid-turn: Unknown + BindingExited.
	subCrash, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-crash", Text: "crash"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	oCrash := <-subCrash.Done
	if oCrash.State != driver.Unknown || !errors.Is(oCrash.Err, driver.ErrDeliveryUnknown) {
		t.Fatalf("expected Unknown/ErrDeliveryUnknown on crash, got %+v", oCrash)
	}
	waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.BindingExited })
}

func TestOptionalAPIKeyAuthNeverInteractive(t *testing.T) {
	t.Setenv("FAKE_AGY_REQUIRE_API_KEY", "1")
	t.Setenv("GEMINI_API_KEY", "")

	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Without GEMINI_API_KEY, must fail cleanly with ErrCreateNotWritten + ErrUnavailable.
	if _, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1}); !errors.Is(err, driver.ErrCreateNotWritten) || !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("expected ErrCreateNotWritten+ErrUnavailable without key, got %v", err)
	}

	// With GEMINI_API_KEY set, non-interactive authenticate("gemini-api-key") succeeds.
	t.Setenv("GEMINI_API_KEY", "offline-test-key")
	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 2})
	if err != nil {
		t.Fatalf("Open with GEMINI_API_KEY failed: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestOpenInitialSettingsFailureDoesNotDeadlockAndOrdersIdentityReady(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Invalid initial thinking must fail promptly without deadlocking in Close()
	// and must NOT wrap ErrCreateNotWritten because session/new already succeeded.
	_, err := d.Open(ctx, driver.OpenRequest{
		CWD:             cwd,
		Epoch:           1,
		InitialModel:    driver.Model{Provider: "antigravity", ID: "gemini-4-flash"},
		InitialThinking: "medium",
	})
	if !errors.Is(err, driver.ErrSettingsUnconfirmed) || errors.Is(err, driver.ErrCreateNotWritten) {
		t.Fatalf("expected ErrSettingsUnconfirmed without ErrCreateNotWritten, got %v", err)
	}

	// Valid initial settings must still emit IdentityReady as Seq == 1 with applied state.
	b, err := d.Open(ctx, driver.OpenRequest{
		CWD:             cwd,
		Epoch:           2,
		InitialModel:    driver.Model{Provider: "antigravity", ID: "gemini-4-flash"},
		InitialThinking: "low",
	})
	if err != nil {
		t.Fatalf("Open with valid initial settings: %v", err)
	}
	defer b.Close()
	select {
	case ev := <-b.Events():
		if ev.Kind != driver.IdentityReady || ev.Seq != 1 || ev.State == nil || ev.State.Model == nil ||
			ev.State.Model.ID != "gemini-4-flash" || ev.State.Thinking == nil || *ev.State.Thinking != "low" {
			t.Fatalf("expected IdentityReady Seq=1 with flash/low state, got %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for IdentityReady")
	}
}

func TestConfigTimeoutInvalidatesCacheAndReconfirmsBeforeSend(t *testing.T) {
	hangFlag := filepath.Join(t.TempDir(), "hung.once")
	t.Setenv("FAKE_AGY_CONFIG_HANG_ONCE", hangFlag)

	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()
	rr := b.(driver.RequestRunner)

	// 1. Trigger an uncertain timeout on set_config_option("model", "gemini-4-flash"):
	// fake server switches to gemini-4-flash internally without replying.
	shortCtx, shortCancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer shortCancel()
	sub, err := rr.StartRequest(shortCtx, driver.Input{
		OperationID: "op-timeout",
		Provider:    "antigravity",
		Model:       "gemini-4-flash",
		Thinking:    "low",
		Text:        "should not send",
	}, nil)
	if !errors.Is(err, driver.ErrSettingsUnconfirmed) || sub.State != driver.RequestNotWritten {
		t.Fatalf("expected ErrSettingsUnconfirmed/NotWritten on config timeout, got state=%v err=%v", sub.State, err)
	}

	// 2. Subsequent send without explicit model must fail closed while unconfirmed.
	subEmpty, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-empty-model", Text: "must refuse"}, nil)
	if !errors.Is(err, driver.ErrSettingsUnconfirmed) || subEmpty.State != driver.RequestNotWritten {
		t.Fatalf("expected ErrSettingsUnconfirmed for empty model after timeout, got state=%v err=%v", subEmpty.State, err)
	}

	// 3. Subsequent send requesting the OLD cached model ("gemini-4-neon", "high")
	// MUST still call session/set_config_option to restore and confirm server state,
	// rather than trusting stale cache and sending on gemini-4-flash!
	subReconfirm, err := rr.StartRequest(ctx, driver.Input{
		OperationID: "op-reconfirm",
		Provider:    "antigravity",
		Model:       "gemini-4-neon",
		Thinking:    "high",
		Text:        "check-actual",
	}, nil)
	if err != nil || subReconfirm.State != driver.RequestPending {
		t.Fatalf("StartRequest(reconfirm): state=%v err=%v", subReconfirm.State, err)
	}
	out := <-subReconfirm.Done
	if out.State != driver.Accepted || out.Outcome != driver.TurnCompleted {
		t.Fatalf("reconfirm outcome: %+v", out)
	}
	h, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	if err != nil || len(h.Records) == 0 || h.Records[len(h.Records)-1].Text != "reply:gemini-4-neon:high:check-actual" {
		t.Fatalf("stale model used instead of reconfirming: err=%v records=%+v", err, h.Records)
	}
}

func TestResumeVerifiesStorageBeforeLaunchingSubprocess(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	key := b.Source().Key
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Enable trace file; invalid resume attempts must fail before spawning agy acp.
	traceFile := filepath.Join(t.TempDir(), "resume-trace.jsonl")
	t.Setenv("FAKE_AGY_TRACE_FILE", traceFile)

	wrongCWD := t.TempDir()
	if _, err := d.Open(ctx, driver.OpenRequest{CWD: wrongCWD, Resume: &key, Epoch: 2}); !errors.Is(err, driver.ErrHistory) {
		t.Fatalf("expected ErrHistory on mismatched resume CWD, got %v", err)
	}
	missing := driver.NativeKey{Kind: "agy", Namespace: d.Namespace(), ID: "missing-session"}
	if _, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Resume: &missing, Epoch: 3}); !errors.Is(err, driver.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on missing resume DB, got %v", err)
	}
	if _, err := os.Stat(traceFile); !os.IsNotExist(err) {
		t.Fatalf("invalid resume launched agy subprocess unexpectedly: stat err=%v", err)
	}
}

func TestImmediateExitAfterReplyDeliversVerdictBeforeBindingExited(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()

	sub, err := b.(driver.RequestRunner).StartRequest(ctx, driver.Input{OperationID: "op-exit", Text: "exit-after-reply"}, nil)
	if err != nil || sub.State != driver.RequestPending {
		t.Fatalf("StartRequest(exit-after-reply): state=%v err=%v", sub.State, err)
	}
	waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.BindingExited })
	// Because pumpLoop waits for observeRequest before emitting BindingExited,
	// sub.Done must already contain the Accepted/TurnCompleted verdict immediately.
	select {
	case out, ok := <-sub.Done:
		if !ok || out.State != driver.Accepted || out.Outcome != driver.TurnCompleted {
			t.Fatalf("expected Accepted/TurnCompleted before BindingExited, got ok=%v out=%+v", ok, out)
		}
	default:
		t.Fatal("BindingExited arrived before sub.Done received terminal outcome")
	}
}

func TestDriverReadTitlesUsesCacheAndVerifiesRoot(t *testing.T) {
	d, root, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	sub, err := b.(driver.RequestRunner).StartRequest(ctx, driver.Input{OperationID: "op-title", Text: "stream"}, nil)
	if err != nil {
		_ = b.Close()
		t.Fatalf("StartRequest: %v", err)
	}
	<-sub.Done
	key := b.Source().Key
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	req := driver.TitleRequest{Key: key, CWD: cwd, Modified: 1000}
	if _, ok := d.CachedTitle(req); ok {
		t.Fatal("expected cold CachedTitle miss")
	}
	if got := d.ReadTitles(ctx, []driver.TitleRequest{req}); got[key].Name != "Streamed Title" {
		t.Fatalf("ReadTitles cold = %+v", got)
	}
	if cached, ok := d.CachedTitle(req); !ok || cached.Name != "Streamed Title" {
		t.Fatalf("CachedTitle after warm = (%+v, %v)", cached, ok)
	}
	if dup := d.ReadTitles(ctx, []driver.TitleRequest{req, {Key: key, CWD: "/other", Modified: 1000}}); len(dup) != 0 {
		t.Fatalf("conflicting CWD duplicate served from cache: %+v", dup)
	}

	// Removing DB while root remains trusted: same Modified hits cache, newer Modified misses.
	convPath := filepath.Join(root, "conversations", key.ID+".db")
	if err := os.Rename(convPath, convPath+".bak"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(convPath+".bak", convPath) })
	if hit := d.ReadTitles(ctx, []driver.TitleRequest{req}); hit[key].Name != "Streamed Title" {
		t.Fatalf("ReadTitles did not use TitleCache hit: %+v", hit)
	}
	if miss := d.ReadTitles(ctx, []driver.TitleRequest{{Key: key, CWD: cwd, Modified: 2000}}); len(miss) != 0 {
		t.Fatalf("ReadTitles served stale cache on newer Modified: %+v", miss)
	}

	// Untrusted root fails closed even for cached Modified.
	if err := os.Chmod(root, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	if refused := d.ReadTitles(ctx, []driver.TitleRequest{req}); len(refused) != 0 {
		t.Fatalf("ReadTitles served cached entry for untrusted root: %+v", refused)
	}
}

func TestBindingElicitationLifecycle(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	rr := b.(driver.RequestRunner)
	resp := b.(driver.Responder)

	// 1. Single-question strict enum: submits directly with wire const value.
	sub, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-s1", Text: "elicit:single-select"}, nil)
	require.NoError(t, err)
	ev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
	require.That(t, ev.Dialog.Form && !ev.Dialog.CanApproveOnce && ev.Dialog.Questionnaire != nil, ev.Dialog)
	q := ev.Dialog.Questionnaire.Questions[0]
	require.That(t, q.NoCustom && slices.Equal(q.Options, []string{"PostgreSQL", "SQLite"}) && slices.Equal(q.OptionDescriptions, []string{"Relational SQL server", "Embedded file store"}), q)

	// ApproveOnce and custom text must fail with ErrAnswerNotWritten without consuming.
	for _, bad := range []driver.Answer{
		{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID, ApproveOnce: true},
		{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID, Answer: &view.QuestionAnswer{Custom: []string{"mysql"}}},
	} {
		require.That(t, errors.Is(resp.Answer(ctx, bad), driver.ErrAnswerNotWritten), bad)
	}

	// Concurrent submit race: exactly one succeeds, the other gets ErrNotFound.
	good := driver.Answer{Source: b.Source(), ID: ev.Dialog.ID, OperationID: ev.OperationID, ItemID: ev.ItemID, Answer: &view.QuestionAnswer{Choices: []string{"PostgreSQL"}}}
	resCh := make(chan error, 2)
	for range 2 {
		go func() { resCh <- resp.Answer(ctx, good) }()
	}
	e1, e2 := <-resCh, <-resCh
	require.That(t, (e1 == nil) != (e2 == nil), e1, e2)
	out := <-sub.Done
	require.That(t, out.State == driver.Accepted && out.Outcome == driver.TurnCompleted, out)
	h, err := d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	require.NoError(t, err)
	require.That(t, strings.Contains(h.Records[len(h.Records)-1].Text, `elicitation-accepted:{"engine":"pg"}`), h.Records)

	// 2. User cancel sends action:decline; abort sends action:cancel.
	subDecline, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-dec", Text: "elicit:single-select"}, nil)
	require.NoError(t, err)
	evDecline := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested && e.OperationID == "op-dec" })
	require.NoError(t, resp.Answer(ctx, driver.Answer{Source: b.Source(), ID: evDecline.Dialog.ID, OperationID: evDecline.OperationID, ItemID: evDecline.ItemID, Cancelled: true}))
	<-subDecline.Done
	h, err = d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	require.NoError(t, err)
	require.That(t, h.Records[len(h.Records)-1].Text == "elicitation-action:decline", h.Records[len(h.Records)-1].Text)

	subAbort, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-ab", Text: "elicit:wait"}, nil)
	require.NoError(t, err)
	evAbort := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested && e.OperationID == "op-ab" })
	require.NoError(t, b.(driver.TargetedStopper).StopOperation(ctx, "op-ab", ""))
	waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalEnded && e.Dialog.ID == evAbort.Dialog.ID })
	outAbort := <-subAbort.Done
	require.That(t, outAbort.State == driver.Accepted && outAbort.Outcome == driver.TurnInterrupted, outAbort)
	h, err = d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	require.NoError(t, err)
	require.That(t, h.Records[len(h.Records)-1].Text == "elicitation-action:cancel", h.Records[len(h.Records)-1].Text)

	// 3. Multi-question with review, default, optional skip, and typed JSON encoding.
	subMulti, err := rr.StartRequest(ctx, driver.Input{OperationID: "op-m", Text: "elicit:multi"}, nil)
	require.NoError(t, err)
	evM1 := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested && e.OperationID == "op-m" })
	require.That(t, len(evM1.Dialog.Questionnaire.Questions) == 4 && evM1.Dialog.Questionnaire.Active == 0, evM1.Dialog)
	require.NoError(t, resp.Answer(ctx, driver.Answer{Source: b.Source(), ID: evM1.Dialog.ID, OperationID: evM1.OperationID, ItemID: evM1.ItemID, Answer: &view.QuestionAnswer{Choices: []string{"Production"}}}))
	evM2 := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool {
		return e.Kind == driver.ApprovalRequested && e.OperationID == "op-m" && e.Dialog.Questionnaire.Active == 1
	})
	require.NoError(t, resp.Answer(ctx, driver.Answer{Source: b.Source(), ID: evM2.Dialog.ID, OperationID: evM2.OperationID, ItemID: evM2.ItemID, Answer: &view.QuestionAnswer{Choices: []string{"Auth"}, Custom: []string{"metrics"}}}))
	// Q3 ("strict") already has default=true, so Advance jumps straight to Q4 ("notes", optional)!
	evM4 := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool {
		return e.Kind == driver.ApprovalRequested && e.OperationID == "op-m" && e.Dialog.Questionnaire.Active == 3
	})
	require.That(t, evM4.Dialog.Questionnaire.Questions[3].Optional, evM4.Dialog.Questionnaire)
	// Skip optional Q4 -> enters Review (Active == 4).
	require.NoError(t, resp.Answer(ctx, driver.Answer{Source: b.Source(), ID: evM4.Dialog.ID, OperationID: evM4.OperationID, ItemID: evM4.ItemID, Answer: &view.QuestionAnswer{}}))
	evRev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool {
		return e.Kind == driver.ApprovalRequested && e.OperationID == "op-m" && e.Dialog.Questionnaire.Active == 4
	})
	require.That(t, evRev.Dialog.Questionnaire.Submit == questionnaire.ConfirmAnswers, evRev.Dialog)
	require.NoError(t, resp.Answer(ctx, driver.Answer{Source: b.Source(), ID: evRev.Dialog.ID, OperationID: evRev.OperationID, ItemID: evRev.ItemID, Value: new(questionnaire.ConfirmAnswers)}))
	outMulti := <-subMulti.Done
	require.That(t, outMulti.State == driver.Accepted && outMulti.Outcome == driver.TurnCompleted, outMulti)
	h, err = d.ReadHistory(ctx, b.Source().Key, driver.Span{})
	require.NoError(t, err)
	require.That(t, h.Records[len(h.Records)-1].Text == `elicitation-accepted:{"features":["auth","metrics"],"mode":"prod","strict":true}`, h.Records[len(h.Records)-1].Text)
}

const tinyTestPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestStartRequestImagesLiveColdAndCapabilityDowngrade(t *testing.T) {
	d, _, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()
	rr := b.(driver.RequestRunner)

	// 1. Text + image prompt projects live user image and reads back from sidecar store.
	sub1, err := rr.StartRequest(ctx, driver.Input{
		OperationID: "op-img-1",
		Text:        "inspect pixel",
		Images:      []driver.Image{{MIMEType: "image/png", Data: tinyTestPNG}},
	}, nil)
	require.That(t, err == nil && sub1.State == driver.RequestPending, sub1, err)
	live1 := waitForEvent(t, b, 5*time.Second, func(ev driver.Event) bool {
		return ev.Kind == driver.MessageUpdated && ev.OperationID == "op-img-1" && ev.Live != nil
	})
	require.That(t, len(live1.Live.Items) == 2 &&
		live1.Live.Items[0].Role == "user" &&
		live1.Live.Items[0].Text == "inspect pixel" &&
		len(live1.Live.Items[0].Images) == 1 &&
		live1.Live.Items[0].Images[0].Data == tinyTestPNG, live1.Live)
	out1 := <-sub1.Done
	require.That(t, out1.State == driver.Accepted && out1.Outcome == driver.TurnCompleted, out1)

	// 2. Image-only prompt (empty text) also projects live user item and persists cleanly.
	sub2, err := rr.StartRequest(ctx, driver.Input{
		OperationID: "op-img-2",
		Images:      []driver.Image{{MIMEType: "image/png", Data: tinyTestPNG}},
	}, nil)
	require.That(t, err == nil && sub2.State == driver.RequestPending, sub2, err)
	live2 := waitForEvent(t, b, 5*time.Second, func(ev driver.Event) bool {
		return ev.Kind == driver.MessageUpdated && ev.OperationID == "op-img-2" && ev.Live != nil
	})
	require.That(t, len(live2.Live.Items) == 2 &&
		live2.Live.Items[0].Role == "user" &&
		live2.Live.Items[0].Text == "" &&
		len(live2.Live.Items[0].Images) == 1, live2.Live)
	out2 := <-sub2.Done
	require.That(t, out2.State == driver.Accepted && out2.Outcome == driver.TurnCompleted, out2)

	span, err := d.ReadProjectedSpan(ctx, b.Source().Key, driver.Span{}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(span.Items) == 4 && span.MessageCount == 4, span)
	require.That(t, span.Items[0].Text == "inspect pixel" && len(span.Items[0].Images) == 1 && span.Items[0].Images[0].Data == tinyTestPNG, span.Items[0])
	require.That(t, span.Items[1].Text == "reply:gemini-4-neon:high:inspect pixel:images=1", span.Items[1])
	require.That(t, span.Items[2].Text == "" && len(span.Items[2].Images) == 1 && span.Items[2].Images[0].Data == tinyTestPNG, span.Items[2])
	require.That(t, span.Items[3].Text == "reply:gemini-4-neon:high::images=1", span.Items[3])
	// PublicRecord authorizes text+image user prompt's plain text, and skips empty image-only user record.
	require.That(t, d.PublicRecord(b.Source().Key, span.History.Records[0]), span.History.Records[0])
	require.That(t, !d.PublicRecord(b.Source().Key, span.History.Records[2]), span.History.Records[2])

	// 3. When agent omits promptCapabilities.image, LiveModels downgrades Images=false and StartRequest rejects NotWritten.
	traceNoCap := filepath.Join(t.TempDir(), "nocap.jsonl")
	t.Setenv("FAKE_AGY_NO_IMAGE_CAP", "1")
	t.Setenv("FAKE_AGY_TRACE_FILE", traceNoCap)
	dNoCap, _, cwdNoCap := newTestDriver(t)
	bNoCap, err := dNoCap.Open(ctx, driver.OpenRequest{CWD: cwdNoCap, Epoch: 1})
	require.NoError(t, err)
	defer bNoCap.Close()

	liveModels, err := bNoCap.(driver.LiveCatalog).LiveModels(ctx, nil)
	require.NoError(t, err)
	for _, m := range liveModels {
		require.That(t, !m.Images, "expected live Images=false when promptCapabilities.image=false", m)
	}
	subRej, err := bNoCap.(driver.RequestRunner).StartRequest(ctx, driver.Input{
		OperationID: "op-nocap",
		Text:        "should not send",
		Images:      []driver.Image{{MIMEType: "image/png", Data: tinyTestPNG}},
	}, nil)
	require.That(t, errors.Is(err, driver.ErrUnavailable) && subRej.State == driver.RequestNotWritten, subRej, err)
	rawTrace, err := os.ReadFile(traceNoCap)
	require.NoError(t, err)
	require.That(t, !strings.Contains(string(rawTrace), `"session/prompt"`), string(rawTrace))
}
