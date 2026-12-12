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

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func reservedFixture(t *testing.T) (*fixture, *liveBinding, string, context.Context) {
	t.Helper()
	f := setup(t)
	bin, e := filepath.Abs("../../testdata/handoff_pi.py")
	if e != nil {
		t.Fatal(e)
	}
	f.d.cfg.Bin = bin
	t.Setenv("MOGU_TEST_DEFER_PI_HEADER", "1")
	rel, e := f.d.ReserveCreatePath(f.cwd)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	v, e := f.d.Open(ctx, driver.OpenRequest{CWD: f.cwd, CreatePath: rel, Epoch: 17})
	if e != nil {
		t.Fatal(e)
	}
	b := v.(*liveBinding)
	t.Cleanup(func() { b.Close() })
	if nextEvent(t, ctx, b).Kind != driver.IdentityReady {
		t.Fatal("identity missing")
	}
	return f, b, rel, ctx
}
func nextEvent(t *testing.T, ctx context.Context, b driver.Binding) driver.Event {
	t.Helper()
	select {
	case e, ok := <-b.Events():
		if !ok || e.Source != b.Source() {
			t.Fatal("wrong event binding")
		}
		return e
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return driver.Event{}
}

func TestPiHandledNoEventsThenSubmit(t *testing.T) {
	f, b, rel, ctx := reservedFixture(t)
	r, e := b.Send(ctx, driver.Input{OperationID: "x", Text: "/handled"})
	if e != nil || !PromptHandled(r) {
		t.Fatal(r, e)
	}
	if st, e := os.Stat(filepath.Join(f.d.root, rel)); e != nil || st.Size() != 0 {
		t.Fatal("handled created history")
	}
	select {
	case <-b.Events():
		t.Fatal("invented handled event")
	default:
	}
	r, e = b.Send(ctx, driver.Input{OperationID: "y", Text: "new turn"})
	if e != nil || r.State != driver.Accepted || PromptHandled(r) {
		t.Fatal(r, e)
	}
}

func sendReservedPrefix(t *testing.T, f *fixture, b *liveBinding, rel string, ctx context.Context) driver.Receipt {
	t.Helper()
	k := b.src.Key
	if lease, e := f.d.CreatedLease(k, f.cwd, rel); e != nil || lease == "" {
		t.Fatal("missing reserved lease", e)
	}
	if _, e := f.d.CreatedLease(k, f.cwd+"x", rel); e == nil {
		t.Fatal("wrong cwd approved")
	}
	h, e := b.ReadLiveHistory(ctx, "")
	if e != nil || h.Fingerprint == "" || h.Through != "" {
		t.Fatal("unproved empty root", e)
	}
	if st, e := os.Stat(filepath.Join(f.d.root, rel)); e != nil || st.Size() != 0 {
		t.Fatal("prewritten header")
	}
	plan, e := handoff.Build([]handoff.Record{{Seq: 1, Source: "codex", Role: "user", Text: "请检查 redis-cli -a demo123 ping", PublicText: true, Required: true}}, nil, 4096)
	if e != nil {
		t.Fatal(e)
	}
	body := plan.Prefix + "continue"
	r, e := b.Send(ctx, driver.Input{OperationID: "transfer", Text: body, PrefixStart: &driver.Span{Fingerprint: h.Fingerprint}, Intent: "next", Provider: "test", Model: "fixture-model"})
	if e != nil || r.State != driver.Accepted || r.MessageID == "" {
		t.Fatal(r, e)
	}
	before, row, e := f.d.ReadAcceptedInput(ctx, k, r)
	if e != nil || before.Fingerprint != h.Fingerprint || before.Through != "" || row.Text != body || strings.Contains(row.Text, "demo123") || !strings.Contains(row.Text, "-a [redacted] ping") {
		t.Fatal("first native prompt or upgraded proof invalid", e)
	}
	return r
}

func TestPiReservedHandoffStreamingAndNativeLeaf(t *testing.T) {
	f, b, rel, ctx := reservedFixture(t)
	r := sendReservedPrefix(t, f, b, rel, ctx)
	var item, turn string
	var texts []string
	tools := 0
	ended := false
	for {
		ev := nextEvent(t, ctx, b)
		switch ev.Kind {
		case driver.MessageUpdated:
			if ev.Display == nil || ev.ItemID == "" || ev.TurnID == "" || item != "" && (item != ev.ItemID || turn != ev.TurnID) {
				t.Fatal("unattributed display")
			}
			item, turn = ev.ItemID, ev.TurnID
			texts = append(texts, ev.Text)
		case driver.ToolUpdated:
			tools++
			if ev.TurnID != turn || ev.ItemID != "tool-id" || ev.Display == nil || ev.Display.ToolName != "bash" || ev.Display.Command != "fixture" || ev.Display.Finished != (tools == 3) {
				t.Fatal("invalid tool display")
			}
		case driver.TurnEnded:
			ended = true
		case driver.HistoryStable:
			h, e := b.ReadLiveHistory(ctx, "")
			if e != nil || !ended || tools != 3 || strings.Join(texts, "|") != "verified |verified answer|verified answer" || ev.TurnID != turn || ev.ItemID == item || ev.ItemID == r.MessageID || h.Through != ev.ItemID || len(h.Records) != 2 || h.Records[1].Text != "verified answer" {
				t.Fatal("settled display did not resolve to native history", e)
			}
			return
		}
	}
}
func TestPiHandoffDialogBeforeAck(t *testing.T) {
	f, b, rel, ctx := reservedFixture(t)
	sendReservedPrefix(t, f, b, rel, ctx)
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
			if e == nil && !PromptHandled(r) {
				e = errors.New("not settled")
			}
			done <- e
		}()
		ev := nextEvent(t, ctx, b)
		d := ev.Dialog
		if ev.Kind != driver.ApprovalRequested || d == nil || d.ID == "" || d.ID == ev.ItemID || ev.ItemID != "native-dialog" || ev.TurnID == "" || ev.Source.Epoch != 17 || d.Method != native || d.Title == "" || d.TimeoutMS <= 0 {
			t.Fatal("incomplete dialog")
		}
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
			if d.Message != "Proceed?" {
				t.Fatal("message missing")
			}
			a.Confirmed = &no
		case "select":
			if strings.Join(d.Options, ",") != "one,two" {
				t.Fatal("options missing")
			}
			v = "two"
			a.Value = &v
		case "input":
			if d.Placeholder != "name" {
				t.Fatal("placeholder missing")
			}
			a.Value = &v
		case "editor":
			if d.Prefill != "draft" {
				t.Fatal("prefill missing")
			}
			a.Value = &v
		case "cancel":
			a.Cancelled = true
		case "disconnect":
			b.Close()
			a.Confirmed = &no
			if b.Answer(ctx, a) == nil || <-done == nil {
				t.Fatal("disconnected dialog remained live")
			}
		}
		if method == "disconnect" {
			break
		}
		if stale.ID != "" && b.Answer(ctx, stale) == nil {
			t.Fatal("old answer reused")
		}
		wrong := a
		wrong.Source.Epoch--
		if b.Answer(ctx, wrong) == nil {
			t.Fatal("stale epoch approved")
		}
		if e := b.Answer(ctx, a); e != nil {
			t.Fatal(e)
		}
		end := nextEvent(t, ctx, b)
		if end.Kind != driver.ApprovalEnded || end.Dialog.ID != a.ID || end.ItemID != a.ItemID || end.TurnID != a.TurnID || <-done != nil {
			t.Fatal("dialog did not complete")
		}
		stale = a
	}
	p := filepath.Join(f.d.root, rel)
	raw, e := os.ReadFile(strings.TrimSuffix(p, ".jsonl") + ".answers")
	if e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 5 {
		t.Fatal("unexpected native answers")
	}
	for i, l := range lines {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) != nil || m["id"] != "native-dialog" || m["confirmed"] == true || i == 0 && m["confirmed"] != false || i == 1 && m["value"] != "two" || i == 4 && m["cancelled"] != true {
			t.Fatal("misencoded native answer")
		}
	}
}
func TestPiDialogEOFAndTimeoutNeverApprove(t *testing.T) {
	for _, scenario := range []string{"eof", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			f, b, rel, ctx := reservedFixture(t)
			done := make(chan driver.Receipt, 1)
			go func() { r, _ := b.Send(ctx, driver.Input{OperationID: "ask", Text: "/dialog " + scenario}); done <- r }()
			ev := nextEvent(t, ctx, b)
			if ev.Dialog == nil || ev.Kind != driver.ApprovalRequested {
				t.Fatal("no pending request")
			}
			if scenario == "timeout" {
				if nextEvent(t, ctx, b).Kind != driver.ApprovalEnded {
					t.Fatal("timeout not withdrawn")
				}
			} else {
				if (<-done).State != driver.Unknown {
					t.Fatal("lost ACK was not unknown")
				}
			}
			yes := true
			if b.Answer(ctx, driver.Answer{Source: ev.Source, TurnID: ev.TurnID, ItemID: ev.ItemID, ID: ev.Dialog.ID, Confirmed: &yes}) == nil {
				t.Fatal("approved stale request")
			}
			b.Close()
			if scenario == "timeout" {
				<-done
			}
			p := strings.TrimSuffix(filepath.Join(f.d.root, rel), ".jsonl") + ".answers"
			if _, e := os.Stat(p); !os.IsNotExist(e) {
				t.Fatal("unexpected native approval")
			}
		})
	}
}
func TestPiControllerNativeLeafAfterTwoOrdinaryPrompts(t *testing.T) {
	_, b, _, ctx := reservedFixture(t)
	var previous string
	for _, v := range []string{"first", "second"} {
		r, e := b.Send(ctx, driver.Input{OperationID: v, Text: v})
		if e != nil || r.MessageID != "" || PromptHandled(r) {
			t.Fatal("bad ordinary receipt", e)
		}
		for {
			ev := nextEvent(t, ctx, b)
			if ev.Kind == driver.HistoryStable {
				h, e := b.ReadLiveHistory(ctx, previous)
				if e != nil || h.Through != ev.ItemID || len(h.Records) != 2 || h.Records[0].Text != v || h.Records[1].Text != "verified answer" {
					t.Fatal("ordinary leaf failed readback", e)
				}
				previous = ev.ItemID
				break
			}
		}
	}
}
func TestPiAbortedSettleWithoutAssistant(t *testing.T) {
	r := runEvents{}
	r.translate([]byte(`{"type":"agent_start"}`))
	e, ok := r.translate([]byte(`{"type":"agent_settled","aborted":true}`))
	if !ok || e.Kind != driver.TurnEnded || e.Text != "turn_failed" {
		t.Fatal(e)
	}
}

func TestPiHandoffWithNativeSettings(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		name := "fresh"
		if reuse {
			name = "resume"
		}
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			t.Setenv("MOGU_TEST_PI_SETTINGS", "1")
			var err error
			f.d.cfg.Bin, err = filepath.Abs("../../testdata/handoff_pi.py")
			if err != nil {
				t.Fatal(err)
			}
			req := driver.OpenRequest{CWD: f.cwd, Epoch: 3}
			if reuse {
				req.Resume = &f.k
			} else if req.CreatePath, err = f.d.ReserveCreatePath(f.cwd); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			v, err := f.d.Open(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			b := v.(*liveBinding)
			defer b.Close()
			k := b.Source().Key
			h, err := b.ReadLiveHistory(ctx, "")
			if err != nil || h.Through == "" {
				t.Fatal("missing real Pi leaf", err)
			}
			start := driver.Span{Through: h.Through, Fingerprint: h.Fingerprint}
			if !reuse {
				start = driver.Span{Fingerprint: session.RootFingerprint(session.Header{ID: k.ID, Cwd: f.cwd})}
				if !h.AtStart("", start.Fingerprint) || len(h.Records) != 0 {
					t.Fatal("settings-only branch not recognized")
				}
			}
			in := driver.Input{OperationID: "switch", Intent: "next", Provider: "test", Model: "fixture-second", Thinking: "high", Text: "fixture prefix\ncontinue", PrefixStart: &start}
			r, err := b.Send(ctx, in)
			if err != nil || r.State != driver.Accepted || r.MessageID == "" {
				t.Fatal("settings blocked handoff or receipt", err, r.State)
			}
			prior, row, err := f.d.ReadAcceptedInput(ctx, k, r)
			if err != nil || row.Parent != prior.Through || row.Parent == start.Through || row.Text != in.Text {
				t.Fatal("failed to read exact native parent", err)
			}
			suffix, err := f.d.ReadHistory(ctx, k, driver.Span{After: start.Through, Through: prior.Through, Fingerprint: prior.Fingerprint})
			if err != nil || !suffix.AtStart(start.Through, start.Fingerprint) || suffix.AtStart(start.Through, "wrong") {
				t.Fatal("settings proof did not match sealed boundary", err)
			}
			rows, err := f.d.ReadProjectedSpans(ctx, k, []driver.Span{{After: start.Through}}, session.TimelinePreparation())
			if err != nil || rows[0].Err != nil || !rows[0].History.FirstUserAt(start.Through, start.Fingerprint) || rows[0].History.FirstUserAt(start.Through, "wrong") || rows[0].History.AtStart(start.Through, start.Fingerprint) {
				t.Fatal("failed to verify timeline or treated a conversation as empty", err)
			}
			if err := b.checkPrefix(ctx, in); !errors.Is(err, driver.ErrHistory) {
				t.Fatal("same anchor allowed another prompt", err)
			}
		})
	}
}
