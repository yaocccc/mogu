//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Play the MCP side of a fake Pi writer using only its launch arguments.
type writerMCP struct {
	dir, endpoint, token string
}

func piMCP(t *testing.T, f fixture, pid int) writerMCP {
	t.Helper()
	log := filepath.Join(f.root, "wire.jsonl")
	for _, row := range edgeRows(t, log) {
		if row["kind"] != "start" || row["pid"] != float64(pid) {
			continue
		}
		args := row["argv"].([]any)
		i := slices.Index(args, any("--extension"))
		require.That(t, i >= 0 && i+1 < len(args), "Pi writer started without the temporary MCP extension")
		ext := args[i+1].(string)
		dir := filepath.Dir(ext)
		path := filepath.Join(dir, "connection.json")
		for _, name := range []string{dir, path} {
			st, err := os.Stat(name)
			require.NoError(t, err)
			require.That(t, st.Mode().Perm()&0077 == 0, "MCP credentials accessible outside writer owner")
		}
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var c struct{ Endpoint, Token string }
		require.NoError(t, json.Unmarshal(data, &c))
		require.That(t, c.Token != "" && strings.HasPrefix(c.Endpoint, "http://127.0.0.1:"), "missing writer grant")
		for _, name := range []string{log, ext} {
			raw, err := os.ReadFile(name)
			require.NoError(t, err)
			require.That(t, !strings.Contains(string(raw), c.Token), "MCP credential leaked into journal or extension source")
		}
		return writerMCP{dir, c.Endpoint, c.Token}
	}
	t.Fatal("missing Pi writer launch")
	return writerMCP{}
}

func (w writerMCP) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+w.token)
	return http.DefaultTransport.RoundTrip(r)
}

func (w writerMCP) connect(t *testing.T) *sdk.ClientSession {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "fake-pi", Version: "1"}, nil)
	cs, err := c.Connect(t.Context(), &sdk.StreamableClientTransport{
		Endpoint: w.endpoint, HTTPClient: &http.Client{Transport: w}, DisableStandaloneSSE: true,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { cs.Close() })
	return cs
}

type askResult struct {
	result *sdk.CallToolResult
	err    error
}

func askPi(ctx context.Context, cs *sdk.ClientSession, questions string) <-chan askResult {
	return askMCP(ctx, cs, nil, questions)
}

func askMCP(ctx context.Context, cs *sdk.ClientSession, meta sdk.Meta, questions string) <-chan askResult {
	done := make(chan askResult, 1)
	go func() {
		result, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "ask_question", Meta: meta, Arguments: json.RawMessage(`{"questions":` + questions + `}`)})
		done <- askResult{result, err}
	}()
	return done
}

func waitAsk(t *testing.T, done <-chan askResult) askResult {
	t.Helper()
	select {
	case got := <-done:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("MCP call did not return")
		return askResult{}
	}
}

func checkAsk(t *testing.T, done <-chan askResult, want string) {
	t.Helper()
	got := waitAsk(t, done)
	require.NoError(t, got.err)
	require.That(t, !got.result.IsError && stringify(got.result.StructuredContent) == want, got.result)
}

func reviewQuestion(t *testing.T, w *wire, h string, answers ...string) proto.DialogResponse {
	t.Helper()
	d := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, d.Method == "select" && len(d.Options) > 1 && !d.TrustSession, d)
	for _, answer := range answers {
		require.That(t, strings.Contains(d.Message, answer), "answer missing from review", answer, d)
	}
	send := "Confirm and send"
	require.That(t, d.Questionnaire != nil && d.Questionnaire.Submit == send && d.Questionnaire.Active == len(d.Questionnaire.Questions) && d.Options[0] != send && slices.Contains(d.Options, send), "sending must be explicit", d)
	return proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &send}
}

func TestPiMCPAskQuestion(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	h := i.Session
	a.snapshot(h)
	b.snapshot(h)
	a.turn(i, "/controller-hold")
	cs := piMCP(t, f, pidOf(t, i)).connect(t)
	done := askPi(t.Context(), cs, `[{"question":"Color?","options":["red","blue"]},{"question":"Size?","options":["small"]},{"question":"Why?"}]`)
	dialog := func(method, title string) proto.DialogResponse {
		t.Helper()
		d := a.singleRouteDialog(h, 3*time.Second)
		require.That(t, d.Method == method && strings.Contains(d.Message, title) && d.TimeoutMS == 0, d)
		require.That(t, b.singleRouteDialog(h, 3*time.Second).ID == d.ID, "peers disagree on pending question")
		return proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch}
	}
	p := dialog("select", "Color?")
	p.Page = new(3)
	a.call(proto.MethodSessionDialog, p, nil)
	incomplete := b.singleRouteDialog(h, 3*time.Second)
	form := incomplete.Questionnaire
	require.That(t, form != nil && form.Active == 3 && form.Submit == "" && !slices.Contains(incomplete.Options, "Confirm and send"), "unfinished review is submittable")
	b.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: incomplete.ID, BindingEpoch: &incomplete.BindingEpoch, Value: new("Confirm and send")})
	b.call(proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: incomplete.ID, BindingEpoch: &incomplete.BindingEpoch, Page: new(0)}, nil)
	p = dialog("select", "Color?")
	blue := "blue"
	p.Value = &blue
	a.call(proto.MethodSessionDialog, p, nil)
	b.fails(proto.CodeNotFound, proto.MethodSessionDialog, p)
	p = dialog("select", "Size?")
	opts := b.snapshot(h).Meta.Dialogs[0].Options
	require.That(t, len(opts) == 2 && opts[0] == "small", opts)
	p.Value = &opts[1]
	b.call(proto.MethodSessionDialog, p, nil)
	p = dialog("input", "Size?")
	custom := "extra large"
	p.Value = &custom
	b.call(proto.MethodSessionDialog, p, nil)
	p = dialog("input", "Why?")
	why := "just because"
	p.Value = &why
	a.call(proto.MethodSessionDialog, p, nil)
	confirm := reviewQuestion(t, a, h, "Color?", blue, custom, why)
	select {
	case <-done:
		t.Fatal("returned unconfirmed answers")
	default:
	}
	edit := confirm
	edit.Value = new("Edit answer 2")
	b.call(proto.MethodSessionDialog, edit, nil)
	a.fails(proto.CodeNotFound, proto.MethodSessionDialog, confirm)
	p = dialog("select", "Size?")
	p.Value = new("small")
	a.call(proto.MethodSessionDialog, p, nil)
	confirm = reviewQuestion(t, b, h, blue, "small", why)
	b.call(proto.MethodSessionDialog, confirm, nil)
	a.fails(proto.CodeNotFound, proto.MethodSessionDialog, confirm)
	checkAsk(t, done, `{"answers":["blue","small","just because"],"cancelled":false}`)

	done = askPi(t.Context(), cs, `[{"question":"First?"},{"question":"Last?"}]`)
	p = dialog("input", "First?")
	p.Value = &why
	a.call(proto.MethodSessionDialog, p, nil)
	p = dialog("input", "Last?")
	p.Cancelled = true
	b.call(proto.MethodSessionDialog, p, nil)
	checkAsk(t, done, `{"cancelled":true}`)
	require.That(t, commands(t, f.root, "prompt") == 1 && commands(t, f.root, "extension_ui_response") == 0, "answer escaped the MCP request")
}

func TestPiMCPMultiSelect(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	h := i.Session
	w.snapshot(h)
	w.turn(i, "/controller-hold")
	cs := piMCP(t, f, pidOf(t, i)).connect(t)
	// Single-question multi-select submits directly without a review step.
	const single = `[{"label":"Places","question":"Which?","options":["A, B","C","D","C\u200d"],"multiSelect":true}]`
	done := askPi(t.Context(), cs, single)
	d := w.singleRouteDialog(h, 3*time.Second)
	form := d.Questionnaire
	require.That(t, form != nil && form.Active == 0 && len(form.Questions) == 1 && form.Questions[0].Label == "Places" && form.Questions[0].MultiSelect && len(form.Questions[0].Options) == 4, d)
	p := proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch}
	for _, invalid := range [][]string{{}, {"C", "C"}, {"unknown"}} {
		p.Answer = &view.QuestionAnswer{Choices: invalid}
		w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, p)
	}
	p.Page = new(1)
	p.Answer = nil
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, p)
	p.Page = nil
	p.Answer = &view.QuestionAnswer{Choices: []string{"C", "A, B", d.Options[3]}, Custom: []string{"custom", "another"}}
	p.Value = new("D")
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, p)
	p.Value = nil
	w.call(proto.MethodSessionDialog, p, nil)
	checkAsk(t, done, "{\"answers\":[[\"A, B\",\"C\",\"C\u200d\",\"custom\",\"another\"]],\"cancelled\":false}")

	// Multi-question with multi-select preserves saved choices across review/edit.
	const batch = `[{"label":"Places","question":"Which?","options":["A, B","C","D","C\u200d"],"multiSelect":true},{"question":"Why?"}]`
	done = askPi(t.Context(), cs, batch)
	d = w.singleRouteDialog(h, 3*time.Second)
	p = proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Answer: &view.QuestionAnswer{Choices: []string{"C", "A, B", d.Options[3]}, Custom: []string{"custom", "another"}}}
	w.call(proto.MethodSessionDialog, p, nil)
	d2 := w.singleRouteDialog(h, 3*time.Second)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: d2.ID, BindingEpoch: &d2.BindingEpoch, Value: new("because")}, nil)
	send := reviewQuestion(t, w, h, "A, B", "C", "custom", "another", "because")
	edit := send
	edit.Value, edit.Page = nil, new(0)
	w.call(proto.MethodSessionDialog, edit, nil)
	w.fails(proto.CodeNotFound, proto.MethodSessionDialog, send)
	reopened := w.singleRouteDialog(h, 3*time.Second)
	saved := reopened.Questionnaire.Questions[0].Answer
	require.That(t, saved != nil && slices.Equal(saved.Choices, []string{"A, B", "C", d.Options[3]}) && slices.Equal(saved.Custom, p.Answer.Custom), "lost saved choices on edit", saved)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: reopened.ID, BindingEpoch: &reopened.BindingEpoch, Answer: saved}, nil)
	send = reviewQuestion(t, w, h, "custom", "because")
	w.call(proto.MethodSessionDialog, send, nil)
	checkAsk(t, done, "{\"answers\":[[\"A, B\",\"C\",\"C\u200d\",\"custom\",\"another\"],\"because\"],\"cancelled\":false}")

	// Cancelling a single-question prompt discards immediately.
	done = askPi(t.Context(), cs, single)
	d = w.singleRouteDialog(h, 3*time.Second)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Cancelled: true}, nil)
	checkAsk(t, done, `{"cancelled":true}`)
}

func (w writerMCP) cleaned(t *testing.T) {
	t.Helper()
	_, err := os.Stat(w.dir)
	require.That(t, errors.Is(err, os.ErrNotExist), "writer left its MCP files behind")
}

func (w writerMCP) listenerClosed(t *testing.T) {
	t.Helper()
	w.cleaned(t)
	req, err := http.NewRequestWithContext(t.Context(), "GET", w.endpoint, nil)
	require.NoError(t, err)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("MCP listener survived the last writer")
	}
	require.That(t, errors.Is(err, syscall.ECONNREFUSED), err)
}

func (w writerMCP) unauthorized(t *testing.T, endpoint string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", endpoint, nil)
	require.NoError(t, err)
	resp, err := w.RoundTrip(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.That(t, resp.StatusCode == http.StatusUnauthorized, "old writer still authorized", resp.StatusCode)
}

func TestPiMCPWithdrawal(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i, j := w.create(), w.create()
	w.snapshot(i.Session)
	w.snapshot(j.Session)
	op := w.turn(i, "/controller-hold")
	w.turn(j, "/controller-hold")
	first, second := piMCP(t, f, pidOf(t, i)), piMCP(t, f, pidOf(t, j))
	require.That(t, first.endpoint == second.endpoint && first.token != second.token, "expected separate grants on a shared listener")
	cs := first.connect(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pending := askPi(ctx, cs, `[{"question":"A"}]`)
	other := askPi(t.Context(), second.connect(t), `[{"question":"B"}]`)
	a := w.singleRouteDialog(i.Session, 3*time.Second)
	b := w.singleRouteDialog(j.Session, 3*time.Second)
	require.That(t, a.Message == "A" && b.Message == "B", a, b)
	parallel := waitAsk(t, askPi(t.Context(), first.connect(t), `[{"question":"also A"}]`))
	require.NoError(t, parallel.err)
	require.That(t, parallel.result.IsError && w.singleRouteDialog(i.Session, 3*time.Second).ID == a.ID, "parallel call replaced the original")
	cancel()
	require.That(t, waitAsk(t, pending).err != nil, "disconnected call succeeded")
	w.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
	w.fails(proto.CodeNotFound, proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: a.ID, BindingEpoch: &a.BindingEpoch, Cancelled: true})

	pending = askPi(t.Context(), cs, `[{"question":"A again"}]`)
	a = w.singleRouteDialog(i.Session, 3*time.Second)
	w.call(proto.MethodSessionAbort, proto.SessionRef{Session: i.Session, BindingEpoch: &a.BindingEpoch, Operation: op.OperationID}, nil)
	got := waitAsk(t, pending)
	require.That(t, got.err != nil || got.result.IsError, "interrupt fabricated an answer")
	// Dialog withdrawal alone does not settle the abort or its native probe.
	e := edgeFixture{fixture: f, w: w}
	w.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 && e.op(op.OperationID).State == "failed" && f.s.SessionRefreshIdle(i.Session)
	})
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	first.cleaned(t)
	first.unauthorized(t, second.endpoint)
	require.That(t, w.singleRouteDialog(j.Session, 3*time.Second).ID == b.ID, "interrupted the other writer")
	w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: j.Session, Dialog: b.ID, BindingEpoch: &b.BindingEpoch, Value: new("only B")}, nil)
	checkAsk(t, other, `{"answers":["only B"],"cancelled":false}`)
}

func TestPiMCPBrokenStreamWithdrawsReview(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	w.snapshot(i.Session)
	w.turn(i, "/controller-hold")
	done := askPi(t.Context(), piMCP(t, f, pidOf(t, i)).connect(t), `[{"question":"Proceed?"},{"question":"Reason?"}]`)
	d := w.singleRouteDialog(i.Session, 3*time.Second)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: new("yes")}, nil)
	d2 := w.singleRouteDialog(i.Session, 3*time.Second)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: d2.ID, BindingEpoch: &d2.BindingEpoch, Value: new("ready")}, nil)
	send := reviewQuestion(t, w, i.Session, "yes", "ready")
	f.control(t, i, `{"type":"session_info_changed","name":42}`)
	w.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
	w.fails(proto.CodeNotFound, proto.MethodSessionDialog, send)
	got := waitAsk(t, done)
	require.That(t, got.err != nil || got.result.IsError, "stream failure delivered unconfirmed answers")
}

// A valid suggestion or answer can expand when invisible characters are
// made visible. Neither the question nor its review may be auto-declined.
func TestPiMCPEscapedReview(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	h := i.Session
	w.snapshot(h)
	w.turn(i, "/controller-hold")
	option := "A" + strings.Repeat("x", 1020) + "\u200d"
	done := askPi(t.Context(), piMCP(t, f, pidOf(t, i)).connect(t),
		`[{"question":"Which?","options":["`+option+`"]},{"question":"A?"},{"question":"B?"},{"question":"C?"},{"question":"D?"},{"question":"E?"}]`)
	answer := func(d proto.Dialog, value string) {
		w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &value}, nil)
	}
	d := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, d.Method == "select" && len(d.Options) == 2, "lost suggestion")
	answer(d, d.Options[0])
	text := "visible" + strings.Repeat("\u00ad", 4080)
	for range 5 {
		answer(w.singleRouteDialog(h, 3*time.Second), text)
	}
	review := reviewQuestion(t, w, h, "Which?", "E?", "visible")
	review.Page, review.Value = new(1), nil
	w.call(proto.MethodSessionDialog, review, nil)
	edit := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, edit.Questionnaire.Questions[1].Answer.Custom[0] == text, "lost custom text when reopening a page")
	answer(edit, text)
	w.call(proto.MethodSessionDialog, reviewQuestion(t, w, h, "Which?", "E?", "visible"), nil)
	want, err := json.Marshal(map[string]any{"cancelled": false, "answers": []string{option, text, text, text, text, text}})
	require.NoError(t, err)
	checkAsk(t, done, string(want))
}

func TestPiMCPIncompleteOversizedReview(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	h := i.Session
	w.snapshot(h)
	w.turn(i, "/controller-hold")
	done := askPi(t.Context(), piMCP(t, f, pidOf(t, i)).connect(t), `[{"question":"A?","multiSelect":true},{"question":"B?","multiSelect":true},{"question":"C?"}]`)
	var texts []string
	for _, letter := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		texts = append(texts, letter+strings.Repeat("\u00ad", 4080))
	}
	respond := func(p proto.DialogResponse) {
		t.Helper()
		d := w.singleRouteDialog(h, 3*time.Second)
		p.Session, p.Dialog, p.BindingEpoch = h, d.ID, &d.BindingEpoch
		w.call(proto.MethodSessionDialog, p, nil)
	}
	for range 2 {
		respond(proto.DialogResponse{Answer: &view.QuestionAnswer{Custom: texts}})
	}
	respond(proto.DialogResponse{Page: new(3)})
	d := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, d.Questionnaire.Active == 3 && d.Questionnaire.Submit == "", "incomplete answers may not be sent")
	respond(proto.DialogResponse{Page: new(0)})
	respond(proto.DialogResponse{Cancelled: true})
	checkAsk(t, done, `{"cancelled":true}`)
}

func TestPiMCPCorrectOversizedAnswer(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	w.snapshot(i.Session)
	w.turn(i, "/controller-hold")
	done := askPi(t.Context(), piMCP(t, f, pidOf(t, i)).connect(t), `[{"question":"Notes?"}]`)
	answer := func(value string) {
		d := w.singleRouteDialog(i.Session, 3*time.Second)
		w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &value}, nil)
	}
	answer(strings.Repeat("a", 17000))
	d := w.singleRouteDialog(i.Session, 3*time.Second)
	require.That(t, d.Questionnaire != nil && d.Questionnaire.Active == 0 && strings.Contains(d.Questionnaire.Problem, "8192") && strings.Contains(d.Message, "8192"), d)
	answer("short")
	checkAsk(t, done, `{"answers":["short"],"cancelled":false}`)
}

func TestPiMCPShutdown(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	w.snapshot(i.Session)
	w.turn(i, "/controller-hold")
	writer := piMCP(t, f, pidOf(t, i))
	done := askPi(t.Context(), writer.connect(t), `[{"question":"Pending"}]`)
	w.singleRouteDialog(i.Session, 3*time.Second)

	w.call(proto.MethodDaemonShutdown, nil, nil)
	require.NoError(t, f.s.Close())
	got := waitAsk(t, done)
	require.That(t, got.err != nil || got.result.IsError, "shutdown fabricated an answer")
	writer.listenerClosed(t)
}

func TestPiMCPIdleReplacement(t *testing.T) {
	f := setup(t, 350*time.Millisecond)
	w := f.connect(t)
	i := w.create()
	w.snapshot(i.Session)
	old := piMCP(t, f, pidOf(t, i))
	cold := func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold }
	w.until(i.Session, 3*time.Second, cold)
	old.listenerClosed(t)

	w.turn(i, "/controller-hold")
	resumed := (edgeFixture{fixture: f}).piControlRef(t)
	fresh := piMCP(t, f, pidOf(t, resumed))
	require.That(t, old.token != fresh.token, "resumed writer reused the old credential")
	old.unauthorized(t, fresh.endpoint)
	done := askPi(t.Context(), fresh.connect(t), `[{"question":"Still here?"}]`)
	w.singleRouteDialog(i.Session, 3*time.Second)
	f.control(t, resumed, `{"type":"fixture_exit"}`)
	w.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 0
	})
	fresh.listenerClosed(t)
	got := waitAsk(t, done)
	require.That(t, got.err != nil || got.result.IsError, "exit fabricated an answer")
}
