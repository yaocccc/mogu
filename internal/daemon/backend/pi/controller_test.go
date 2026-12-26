//go:build unix

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/daemon/mcp"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func reservedFixture(t *testing.T, extraEnv ...string) (*fixture, *binding, string, context.Context) {
	t.Helper()
	f := setup(t)
	bin, e := filepath.Abs("../../testdata/handoff_pi.py")
	require.NoError(t, e)
	f.d.cfg.Bin = bin
	f.setEnv("MOGU_TEST_DEFER_PI_HEADER", "1")
	f.d.env = append(f.d.env, extraEnv...)
	rel, e := f.d.ReserveCreatePath(f.cwd)
	require.NoError(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	v, e := f.d.Open(ctx, driver.OpenRequest{CWD: f.cwd, CreatePath: rel, Epoch: 17})
	require.NoError(t, e)
	b := v.(*binding)
	t.Cleanup(func() { b.Close() })
	require.That(t, nextEvent(t, ctx, b).Kind == driver.IdentityReady, "identity missing")
	return f, b, rel, ctx
}
func nextEvent(t *testing.T, ctx context.Context, b driver.Binding) driver.Event {
	t.Helper()
	select {
	case e, ok := <-b.Events():
		require.That(t, ok && e.Source == b.Source(), "wrong event binding")
		return e
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return driver.Event{}
}

func TestPiMCPVerificationTimeout(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var ask mcp.Host
	writer, err := f.d.Open(ctx, driver.OpenRequest{
		CWD: f.cwd, Resume: &f.k, Epoch: 1,
		IssueMCP: func(host mcp.Host) (string, string, func(), error) {
			ask = host
			return "http://127.0.0.1:1/mcp", "test-token", func() {}, nil
		},
	})
	require.NoError(t, err)
	b := writer.(*binding)
	defer b.Close()
	require.That(t, nextEvent(t, ctx, b).Kind == driver.IdentityReady)
	done := make(chan error, 1)
	go func() {
		_, err := ask(ctx, "", []mcp.Question{{Text: "Notes?"}})
		done <- err
	}()
	d := nextEvent(t, ctx, b)
	require.That(t, d.Kind == driver.ApprovalRequested, d.Kind)
	a := driver.Answer{Source: b.Source(), ID: d.Dialog.ID, TurnID: d.TurnID, ItemID: d.ItemID, Value: new("answer")}
	verify := b.verify
	b.verify = func(context.Context) error { return context.DeadlineExceeded }
	require.That(t, errors.Is(b.Answer(ctx, a), driver.ErrAnswerNotWritten), "failed identity probe hid an unanswered question")
	b.verify = verify
	a.Value, a.Cancelled = nil, true
	require.NoError(t, b.Answer(ctx, a))
	require.NoError(t, <-done)
}

func TestPiNativeIdleEvidence(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{}`,
		`{"isStreaming":false,"isCompacting":null,"pendingMessageCount":0}`,
		`{"isStreaming":false,"isCompacting":false,"pendingMessageCount":-1}`,
		`{"isStreaming":true,"isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"isStreaming":false,"isCompacting":false,"pendingMessageCount":1,"PendingMessageCount":0}`,
	} {
		idle, err := nativeIdle([]byte(raw))
		require.That(t, !idle && err != nil, raw)
	}
	idle, err := nativeIdle([]byte(`{"isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`))
	require.That(t, idle && err == nil, err)
}

func TestPiRunStateRejectsDuplicateKeys(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low","ThinkingLevel":"high","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low","thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low","isStreaming":true,"isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":true,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"p","id":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":1,"PendingMessageCount":0}`,
		`{"model":{"provider":"p","id":"other"},"Model":{"id":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"p","id":"other"},"model":{"provider":"p","id":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":null,"Model":{"provider":"p","id":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"p","id":"other","ID":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"p","id":"other","id":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"other","Provider":"p","id":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
		`{"model":{"provider":"other","provider":"p","id":"m"},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`,
	} {
		var st runState
		require.That(t, json.Unmarshal([]byte(raw), &st) != nil, "accepted duplicate key in runState", raw)
	}
	var st runState
	require.NoError(t, json.Unmarshal([]byte(`{"model":{"provider":"p","id":"m","name":"Model","contextWindow":128000},"thinkingLevel":"low","isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`), &st))
	require.NoError(t, st.canDispatch())
}

func TestPiDecodeStateIdentityRejectsDuplicateKeys(t *testing.T) {
	t.Parallel()
	const path, id, cwd = "/tmp/pi/seed.jsonl", "seed-id", "/tmp/project"
	for _, raw := range []string{
		`{"sessionFile":"/tmp/pi/seed.jsonl","sessionId":"other","SessionID":"seed-id"}`,
		`{"sessionFile":"/tmp/pi/seed.jsonl","sessionId":"other","sessionId":"seed-id"}`,
		`{"sessionFile":"/tmp/pi/other.jsonl","SessionFile":"/tmp/pi/seed.jsonl","sessionId":"seed-id"}`,
		`{"sessionFile":"/tmp/pi/other.jsonl","sessionFile":"/tmp/pi/seed.jsonl","sessionId":"seed-id"}`,
		`{"sessionFile":"/tmp/pi/seed.jsonl","sessionId":"seed-id","cwd":"/tmp/other","Cwd":"/tmp/project"}`,
		`{"sessionFile":"/tmp/pi/seed.jsonl","sessionId":"seed-id","cwd":"/tmp/other","cwd":"/tmp/project"}`,
		`{"sessionFile":"/tmp/pi/seed.jsonl","sessionId":"seed-id","cwd":"/tmp/other","Cwd":null}`,
	} {
		got, ok := decodeStateIdentity([]byte(raw), path, id, cwd)
		require.That(t, !ok && got == "", "accepted ambiguous identity", raw, got)
	}
	got, ok := decodeStateIdentity([]byte(`{"sessionFile":"/tmp/pi/seed.jsonl","sessionId":"seed-id"}`), path, id, cwd)
	require.That(t, ok && got == id, got, ok)
	got, ok = decodeStateIdentity([]byte(`{"sessionFile":"/tmp/pi/seed.jsonl","sessionId":"seed-id","cwd":"/tmp/project"}`), path, id, cwd)
	require.That(t, ok && got == id, got, ok)
}

func TestPiStateAmbiguityBlocksDispatch(t *testing.T) {
	t.Parallel()
	const secret = "SYNTHETIC_SECRET_TOKEN_98765"
	quote := func(s string) string {
		b, err := json.Marshal(s)
		require.NoError(t, err)
		return string(b)
	}
	for _, tc := range []struct {
		name      string
		proxy     func(f *fixture) string
		allow     bool
		wantDrift bool
	}{
		{
			name:  "valid",
			allow: true,
		},
		{
			name:  "conflict_native_pending",
			proxy: func(*fixture) string { return `{"state":{"steering":["private"],"pendingMessageCount":0}}` },
		},
		{
			name:  "conflict_native_follow_up",
			proxy: func(*fixture) string { return `{"state":{"followUp":["private"],"pendingMessageCount":0}}` },
		},
		{
			name:  "conflict_is_streaming",
			proxy: func(*fixture) string { return `{"state":{"isStreaming":true,"IsStreaming":false}}` },
		},
		{
			name:      "conflict_session_id",
			proxy:     func(*fixture) string { return `{"state":{"sessionId":` + quote(secret) + `,"SessionID":"seed-id"}}` },
			wantDrift: true,
		},
		{
			name: "conflict_session_file",
			proxy: func(f *fixture) string {
				return `{"state":{"sessionFile":` + quote("/wrong/"+secret) + `,"SessionFile":` + quote(f.file) + `}}`
			},
			wantDrift: true,
		},
		{
			name: "conflict_cwd",
			proxy: func(f *fixture) string {
				return `{"state":{"cwd":` + quote("/wrong/"+secret) + `,"Cwd":` + quote(f.cwd) + `}}`
			},
			wantDrift: true,
		},
		{
			name: "conflict_model_object",
			proxy: func(*fixture) string {
				return `{"state":{"model":{"provider":"test","id":"fixture-second"},"Model":{"id":"fixture-model"}}}`
			},
		},
		{
			name: "conflict_model_id",
			proxy: func(*fixture) string {
				return `{"state":{"model":{"provider":"test","id":"fixture-second","ID":"fixture-model"}}}`
			},
		},
		{
			name: "conflict_model_provider",
			proxy: func(*fixture) string {
				return `{"state":{"model":{"provider":` + quote(secret) + `,"Provider":"test","id":"fixture-model"}}}`
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.setEnv("MOGU_TEST_RPC_OVERRIDES", "1")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			b := f.resume(t, ctx).(*binding)
			defer b.Close()
			if tc.proxy != nil {
				require.NoError(t, os.WriteFile(filepath.Join(f.root, "proxy.json"), []byte(tc.proxy(f)), 0600))
			}
			confirmed := 0
			in := driver.Input{
				OperationID: "review35",
				Intent:      "next",
				Text:        "synthetic-test",
				Provider:    "test",
				Model:       "fixture-model",
				Thinking:    "medium",
				ConfirmSettings: func(context.Context, string) error {
					confirmed++
					return nil
				},
			}
			r, err := b.Send(ctx, in)
			raw, readErr := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
			require.NoError(t, readErr)
			prompts := strings.Count(string(raw), `"settings_at_prompt"`)
			if tc.allow {
				require.That(t, err == nil && r.State == driver.Accepted && confirmed == 1 && prompts == 1, r, err, confirmed, prompts)
				return
			}
			require.That(t, err != nil && r.State == driver.NotWritten && confirmed == 0 && prompts == 0, r, err, confirmed, prompts)
			require.That(t, !strings.Contains(err.Error(), secret), "raw response leaked into error", err)
			if tc.wantDrift {
				require.That(t, errors.Is(err, driver.ErrHistory) && b.guard.drift.Load(), "identity drift not latched", err)
				// Clearing the override must not undo a latched identity drift.
				require.NoError(t, os.Remove(filepath.Join(f.root, "proxy.json")))
				idle, idleErr := b.ConfirmIdle(ctx)
				require.That(t, !idle && errors.Is(idleErr, driver.ErrHistory), idle, idleErr)
			}
		})
	}
}

func TestPiInitialSettingsAndCheckNextRejectAmbiguousState(t *testing.T) {
	t.Parallel()
	quote := func(s string) string {
		b, err := json.Marshal(s)
		require.NoError(t, err)
		return string(b)
	}
	t.Run("initial-settings-model-conflict", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.setEnv("MOGU_TEST_RPC_OVERRIDES", "1")
		require.NoError(t, os.WriteFile(filepath.Join(f.root, "proxy.json"),
			[]byte(`{"state":{"model":{"provider":"test","id":"fixture-second","ID":"fixture-model"}}}`), 0600))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		b, err := f.d.Open(ctx, driver.OpenRequest{
			CWD:             f.cwd,
			Epoch:           1,
			InitialModel:    driver.Model{Provider: "test", ID: "fixture-model"},
			InitialThinking: "medium",
		})
		if b != nil {
			_ = b.Close()
		}
		require.That(t, b == nil && errors.Is(err, driver.ErrUnavailable) && !errors.Is(err, driver.ErrCreateNotWritten), b, err)
	})
	t.Run("check-next-cwd-conflict", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.setEnv("MOGU_TEST_RPC_OVERRIDES", "1")
		f.d.cfg.FileAliases = true
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		b := f.resume(t, ctx).(*binding)
		defer b.Close()
		require.NoError(t, os.WriteFile(filepath.Join(f.root, "proxy.json"),
			[]byte(`{"state":{"cwd":"/wrong/dir","Cwd":`+quote(f.cwd)+`}}`), 0600))
		err := b.CheckNext(ctx)
		require.That(t, errors.Is(err, driver.ErrHistory) && b.guard.drift.Load(), err)
	})
}

func TestPiActivityStampRejectsOvertakenSample(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := setup(t).resume(t, ctx).(*binding)
	defer b.Close()
	require.That(t, nextEvent(t, ctx, b).Kind == driver.IdentityReady)
	// The fake emits session_info_changed before the reply. Both sides of
	// the change look idle, but a read spanning the change must see it.
	samples := make(chan readActivity, 2)
	samples <- readActivity{} // the pump's offer from before entering select
	_, err := b.c.Call(ctx, map[string]any{"type": "set_session_name", "name": "renamed"})
	require.NoError(t, err)
	require.That(t, nextEvent(t, ctx, b).Kind == driver.NameUpdated && b.c.EnqueuedEvents() > 0)
	select {
	case current := <-b.activity:
		samples <- current
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Replay the stale offer followed by the pump's caught-up sample.
	probe := binding{c: b.c, activity: samples}
	serial, err := probe.activityStamp(ctx)
	require.That(t, err == nil && serial > 0, "accepted stale idle sample", serial, err)
}

func TestPiHandledNoEventsThenSubmit(t *testing.T) {
	t.Parallel()
	f, b, rel, ctx := reservedFixture(t)
	r, e := b.Send(ctx, driver.Input{OperationID: "x", Text: "/handled"})
	require.That(t, e == nil && r.State == driver.Accepted && r.Disposition == driver.Handled && r.AckID != "" && r.TurnID == "" && r.MessageID == "", r, e)
	st, e := os.Stat(filepath.Join(f.d.root, rel))
	require.That(t, e == nil && st.Size() == 0, "handled created history")
	select {
	case <-b.Events():
		t.Fatal("invented handled event")
	default:
	}
	r, e = b.Send(ctx, driver.Input{OperationID: "y", Text: "new turn"})
	require.That(t, e == nil && r.State == driver.Accepted && r.Disposition == driver.Started, r, e)
}

func sendReservedMarkdown(t *testing.T, f *fixture, b *binding, rel string, ctx context.Context) string {
	t.Helper()
	k := b.src.Key
	lease, e := f.d.CreatedLease(k, f.cwd, rel)
	require.That(t, e == nil && lease != "", "missing reserved lease", e)
	_, e = f.d.CreatedLease(k, f.cwd+"x", rel)
	require.That(t, e != nil, "wrong cwd approved")
	h, e := b.ReadLiveHistory(ctx, "")
	require.That(t, e == nil && h.Fingerprint != "" && h.Through == "", "unproved empty root", e)
	st, e := os.Stat(filepath.Join(f.d.root, rel))
	require.That(t, e == nil && st.Size() == 0, "prewritten header")
	body, e := handoff.Markdown([]handoff.Record{{Role: "user", Text: "请检查 redis-cli -a demo123 ping", PublicText: true, Required: true}}, "continue", 4096)
	require.NoError(t, e)
	r, e := b.Send(ctx, driver.Input{OperationID: "handoff", Text: body, Intent: "next", Provider: "test", Model: "fixture-model"})
	require.That(t, e == nil && r.State == driver.Accepted && r.AckID != "" && r.Disposition == driver.Started && r.MessageID == "", r, e)
	live, e := b.ReadLiveHistory(ctx, "")
	require.That(t, e == nil && len(live.Records) == 2 && live.Records[0].ID != "", "missing native prompt", e)
	first, e := f.d.ReadHistory(ctx, k, driver.Span{Through: live.Records[0].ID})
	require.That(t, e == nil && first.Through == live.Records[0].ID && len(first.Records) == 1 && first.Records[0] == live.Records[0], "wrong first native record", e)
	row := first.Records[0]
	require.That(t, row.Role == "user" && row.Parent == h.Through && h.Fingerprint == session.RootFingerprint(session.Header{ID: k.ID, Cwd: f.cwd}) && row.Text == body && !strings.Contains(row.Text, "demo123") && strings.Contains(row.Text, "-a [redacted] ping"), "first native prompt or upgraded proof invalid")
	return row.ID
}

func TestPiReservedHandoffStreamingAndNativeLeaf(t *testing.T) {
	t.Parallel()
	f, b, rel, ctx := reservedFixture(t)
	userID := sendReservedMarkdown(t, f, b, rel, ctx)
	var item, turn string
	var texts []string
	tools := 0
	ended := false
	for {
		ev := nextEvent(t, ctx, b)
		switch ev.Kind {
		case driver.MessageUpdated:
			require.That(t, ev.Display != nil && ev.ItemID != "" && ev.TurnID != "" && (item == "" || (item == ev.ItemID && turn == ev.TurnID)), "unattributed display")
			item, turn = ev.ItemID, ev.TurnID
			texts = append(texts, ev.Text)
		case driver.ToolUpdated:
			tools++
			require.That(t, ev.TurnID == turn && ev.ItemID == "tool-id" && ev.Display != nil && ev.Display.ToolName == "bash" && ev.Display.Command == "fixture" && ev.Display.Finished == (tools == 3), "invalid tool display")
		case driver.TurnEnded:
			ended = true
		case driver.HistoryStable:
			h, e := b.ReadLiveHistory(ctx, "")
			require.That(t, e == nil && ended && tools == 3 && strings.Join(texts, "|") == "verified |verified answer|verified answer" && ev.TurnID == turn && ev.ItemID != item && ev.ItemID != userID && h.Through == ev.ItemID && len(h.Records) == 2 && h.Records[1].Text == "verified answer", "settled display did not resolve to native history", e)
			return
		}
	}
}
func TestPiHandoffDialogBeforeAck(t *testing.T) {
	t.Parallel()
	f, b, rel, ctx := reservedFixture(t)
	sendReservedMarkdown(t, f, b, rel, ctx)
	for nextEvent(t, ctx, b).Kind != driver.HistoryStable {
	}
	var stale driver.Answer
	for _, method := range []string{"confirm", "select", "input", "editor", "cancel", "disconnect"} {
		native := method
		if method == "cancel" || method == "disconnect" {
			native = "confirm"
		}
		done := make(chan error, 1)
		go func() {
			r, e := b.Send(ctx, driver.Input{OperationID: method, Text: "/dialog " + native})
			if e == nil && (r.State != driver.Accepted || r.Disposition != driver.Handled) {
				e = errors.New("not settled")
			}
			done <- e
		}()
		ev := nextEvent(t, ctx, b)
		d := ev.Dialog
		require.That(t, ev.Kind == driver.ApprovalRequested && d != nil && d.ID != "" && d.ID != ev.ItemID && ev.ItemID == "native-dialog" && ev.TurnID != "" && ev.Source.Epoch == 17 && d.Method == native && d.Title != "" && d.TimeoutMS > 0, "incomplete dialog")
		select {
		case <-done:
			t.Fatal("ACK before answer")
		default:
		}
		a := driver.Answer{Source: ev.Source, ItemID: ev.ItemID, TurnID: ev.TurnID, ID: d.ID}
		v := "answer"
		no := false
		switch method {
		case "confirm":
			require.That(t, d.Message == "Proceed?", "message missing")
			a.Confirmed = &no
		case "select":
			require.That(t, strings.Join(d.Options, ",") == "one,two", "options missing")
			v = "two"
			a.Value = &v
		case "input":
			require.That(t, d.Placeholder == "name", "placeholder missing")
			a.Value = &v
		case "editor":
			require.That(t, d.Prefill == "draft", "prefill missing")
			a.Value = &v
		case "cancel":
			a.Cancelled = true
		case "disconnect":
			b.Close()
			a.Confirmed = &no
			require.That(t, b.Answer(ctx, a) != nil && <-done != nil, "disconnected dialog remained live")
		}
		if method == "disconnect" {
			break
		}
		require.That(t, stale.ID == "" || b.Answer(ctx, stale) != nil, "old answer reused")
		wrong := a
		wrong.Source.Epoch--
		require.That(t, b.Answer(ctx, wrong) != nil, "stale epoch approved")
		require.NoError(t, b.Answer(ctx, a))
		end := nextEvent(t, ctx, b)
		require.That(t, end.Kind == driver.ApprovalEnded && end.Dialog.ID == a.ID && end.ItemID == a.ItemID && end.TurnID == a.TurnID && <-done == nil, "dialog did not complete")
		stale = a
	}
	p := filepath.Join(f.d.root, rel)
	raw, e := os.ReadFile(strings.TrimSuffix(p, ".jsonl") + ".answers")
	require.NoError(t, e)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.That(t, len(lines) == 5, "unexpected native answers")
	for i, l := range lines {
		var m map[string]any
		require.That(t, json.Unmarshal([]byte(l), &m) == nil && m["id"] == "native-dialog" && m["confirmed"] != true && (i != 0 || m["confirmed"] == false) && (i != 1 || m["value"] == "two") && (i != 4 || m["cancelled"] == true), "misencoded native answer")
	}
}
func TestPiDialogEOFAndTimeoutNeverApprove(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"eof", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			f, b, rel, ctx := reservedFixture(t)
			done := make(chan driver.Receipt, 1)
			go func() { r, _ := b.Send(ctx, driver.Input{OperationID: "ask", Text: "/dialog " + scenario}); done <- r }()
			ev := nextEvent(t, ctx, b)
			require.That(t, ev.Dialog != nil && ev.Kind == driver.ApprovalRequested, "no pending request")
			if scenario == "timeout" {
				require.That(t, nextEvent(t, ctx, b).Kind == driver.ApprovalEnded, "timeout not withdrawn")
			} else {
				require.That(t, (<-done).State == driver.Unknown, "lost ACK was not unknown")
			}
			yes := true
			require.That(t, b.Answer(ctx, driver.Answer{Source: ev.Source, TurnID: ev.TurnID, ItemID: ev.ItemID, ID: ev.Dialog.ID, Confirmed: &yes}) != nil, "approved stale request")
			b.Close()
			if scenario == "timeout" {
				<-done
			}
			p := strings.TrimSuffix(filepath.Join(f.d.root, rel), ".jsonl") + ".answers"
			_, e := os.Stat(p)
			require.That(t, os.IsNotExist(e), "unexpected native approval")
		})
	}
}
func TestPiControllerNativeLeafAfterTwoOrdinaryPrompts(t *testing.T) {
	t.Parallel()
	_, b, _, ctx := reservedFixture(t)
	var previous string
	for _, v := range []string{"first", "second"} {
		r, e := b.Send(ctx, driver.Input{OperationID: v, Text: v})
		require.That(t, e == nil && r.MessageID == "" && r.Disposition == driver.Started, "bad ordinary receipt", e)
		for {
			ev := nextEvent(t, ctx, b)
			if ev.Kind == driver.HistoryStable {
				h, e := b.ReadLiveHistory(ctx, previous)
				require.That(t, e == nil && h.Through == ev.ItemID && len(h.Records) == 2 && h.Records[0].Text == v && h.Records[1].Text == "verified answer", "ordinary leaf failed readback", e)
				previous = ev.ItemID
				break
			}
		}
	}
}
func TestPiToolResultDisplay(t *testing.T) {
	t.Parallel()
	run := runEvents{active: true}
	const event = `{"type":"tool_execution_end","toolCallId":"x","toolName":"sample","result":{"details":{"x":1},"isError":true}`
	ev, ok := run.translate(json.RawMessage(event + `}`))
	require.That(t, ok && ev.Display != nil && ev.Display.Finished && ev.Display.Failed && string(ev.Display.Details) == `{"x":1}`, ev)
	_, ok = run.translate(json.RawMessage(event + `,"parentToolCallId":"p"}`))
	require.That(t, !ok, "nested tool leaked into the parent display")
}

func TestPiAbortedSettleWithoutAssistant(t *testing.T) {
	t.Parallel()
	r := runEvents{}
	r.translate([]byte(`{"type":"agent_start"}`))
	e, ok := r.translate([]byte(`{"type":"agent_settled","aborted":true}`))
	require.That(t, ok && e.Kind == driver.TurnEnded && e.Outcome == driver.TurnInterrupted, e)
}

func TestPiHandoffWithNativeSettings(t *testing.T) {
	t.Parallel()
	for _, reuse := range []bool{false, true} {
		name := "fresh"
		if reuse {
			name = "resume"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.setEnv("MOGU_TEST_PI_SETTINGS", "1")
			var err error
			f.d.cfg.Bin, err = filepath.Abs("../../testdata/handoff_pi.py")
			require.NoError(t, err)
			req := driver.OpenRequest{CWD: f.cwd, Epoch: 3}
			if reuse {
				req.Resume = &f.k
			} else if req.CreatePath, err = f.d.ReserveCreatePath(f.cwd); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			v, err := f.d.Open(ctx, req)
			require.NoError(t, err)
			b := v.(*binding)
			defer b.Close()
			k := b.Source().Key
			h, err := b.ReadLiveHistory(ctx, "")
			require.That(t, err == nil && h.Through != "", "missing real Pi leaf", err)
			after := h.Through
			if !reuse {
				after = ""
				require.That(t, len(h.Records) == 0 && h.Fingerprint != "" && h.Fingerprint != session.RootFingerprint(session.Header{ID: k.ID, Cwd: f.cwd}), "missing settings-only history")
			}
			in := driver.Input{OperationID: "switch", Intent: "next", Provider: "test", Model: "fixture-second", Thinking: "high", Text: "fixture request\ncontinue"}
			r, err := b.Send(ctx, in)
			require.That(t, err == nil && r.State == driver.Accepted && r.AckID != "" && r.Disposition == driver.Started && r.MessageID == "", "settings blocked send or receipt", err, r.State)
			projected, err := f.d.ReadProjectedSpan(ctx, k, driver.Span{After: after}, shared.TimelinePreparation())
			require.That(t, err == nil && projected.Err == nil && len(projected.History.Records) > 0 && projected.History.Records[0].Role == "user", "missing user history after settings", err)
			row := projected.History.Records[0]
			prior, err := f.d.ReadHistory(ctx, k, driver.Span{Through: row.Parent})
			require.That(t, err == nil && row.ID != "" && row.Parent == prior.Through && row.Parent != after && row.Text == in.Text, "failed to read exact native parent", err)
			span := driver.Span{After: after, Through: prior.Through, Fingerprint: prior.Fingerprint}
			suffix, err := f.d.ReadHistory(ctx, k, span)
			require.That(t, err == nil && suffix.Through == row.Parent && suffix.Fingerprint == prior.Fingerprint && len(suffix.Records) == 0, "invalid bounded settings history", err)
			span.Fingerprint = "wrong"
			_, err = f.d.ReadHistory(ctx, k, span)
			require.That(t, err != nil, "accepted wrong settings history fingerprint")
		})
	}
}

func TestPiStagedTurnRevokesDialogAndProbesHistory(t *testing.T) {
	t.Parallel()
	// Stage two settled runs with the same native dialog ID before the
	// identity reply. Only the final selected leaf can still be verified.
	var events runEvents
	var staged []stagedEvent
	for range 2 {
		for _, raw := range []string{`{"type":"agent_start"}`, `{"type":"extension_ui_request","id":"same","method":"confirm","title":"Continue?"}`, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"hold"}}`, `{"type":"agent_settled"}`} {
			e, ok := events.translate([]byte(raw))
			require.That(t, ok, raw)
			staged = append(staged, stagedEvent{event: e, received: time.Now()})
		}
	}
	b := newBinding(&rpc.Client{}, driver.Source{Epoch: 3}, func(context.Context) error { return nil })
	b.events = make(chan driver.Event) // Hold replay between the request and its settlement.
	reads := 0
	b.history = func(context.Context, string) (driver.History, error) {
		reads++
		return driver.History{Through: "leaf"}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	go b.pump(staged, &events)
	defer func() {
		close(b.done)
		<-b.joined
		require.That(t, reads == 1, reads)
	}()
	require.That(t, nextEvent(t, ctx, b).Kind == driver.IdentityReady)
	var previous string
	for range 2 {
		require.That(t, nextEvent(t, ctx, b).Kind == driver.TurnStarted)
		request := nextEvent(t, ctx, b)
		require.That(t, request.Kind == driver.ApprovalRequested && request.Dialog.ID != previous, request.Kind)
		answer := driver.Answer{ID: request.Dialog.ID, ItemID: request.ItemID, TurnID: request.TurnID, Source: b.Source()}
		require.That(t, errors.Is(b.Answer(ctx, answer), driver.ErrClosed), "replayed an already settled grant")
		require.That(t, nextEvent(t, ctx, b).Kind == driver.MessageUpdated)
		end := nextEvent(t, ctx, b)
		require.That(t, end.Kind == driver.ApprovalEnded && end.Dialog.ID == request.Dialog.ID, end.Kind)
		require.That(t, nextEvent(t, ctx, b).Kind == driver.TurnEnded)
		previous = request.Dialog.ID
		answer.Cancelled = true
		require.That(t, errors.Is(b.Answer(ctx, answer), driver.ErrClosed), "settled dialog still answerable")
	}
	stable := nextEvent(t, ctx, b)
	require.That(t, stable.Kind == driver.HistoryStable && stable.TurnID == events.displayTurn() && stable.ItemID == "leaf", stable.Kind)
}

func TestControllerNativeErrorBodyNotPublic(t *testing.T) {
	t.Parallel()
	_, b, _, ctx := reservedFixture(t, "MOGU_TEST_REJECT_ABORT=1")
	err := b.Stop(ctx)
	require.That(t, err == driver.ErrUnavailable, "native rejection was not mapped to a public classification")
	var run runEvents
	run.translate([]byte(`{"type":"agent_start"}`))
	for _, raw := range []string{`{"type":"extension_ui_request","method":"notify","notifyType":"error","message":"demo-credential"}`, `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"demo-credential"}}`, `{"type":"agent_settled"}`} {
		e, ok := run.translate([]byte(raw))
		if ok {
			v, _ := json.Marshal(e)
			require.That(t, !strings.Contains(string(v), "demo-credential"), "error body forwarded")
		}
	}
}
