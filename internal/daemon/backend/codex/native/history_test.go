//go:build unix

package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const mixedRead = `{"thread":{"id":"th","sessionId":"tree","cwd":"/work","forkedFromId":"parent","turns":[{"id":"a","status":"completed","itemsView":"full","items":[{"id":"1","type":"userMessage","content":[{"type":"text","text":"question"},{"type":"image","url":"data:image/png;base64,YWJj"},{"type":"localImage","path":"/not-read"}]},{"id":"2","type":"reasoning","summary":["summary"],"content":["private"]},{"id":"3","type":"commandExecution","command":"pwd","cwd":"/work","commandActions":[],"status":"completed","aggregatedOutput":"output","exitCode":0},{"id":"4","type":"agentMessage","text":"answer"}]},{"id":"b","status":"failed","error":{"message":"native failure"},"items":[{"id":"1","type":"userMessage","content":[{"type":"text","text":"question"}]},{"id":"2","type":"fileChange","status":"declined","changes":[{"path":"f","diff":"+new","kind":{"type":"add"}}]},{"id":"3","type":"contextCompaction"},{"id":"4","type":"newVariant","error":"private","arguments":"private"}]}]}}`

func scopeForTest(t testing.TB) (Scope, driver.NativeKey) {
	t.Helper()
	d := t.TempDir()
	require.NoError(t, os.Chmod(d, 0700))
	s, e := NewScope(d, "")
	require.NoError(t, e)
	k, e := s.Key("th")
	require.NoError(t, e)
	return s, k
}
func TestForkPoint(t *testing.T) {
	s, k := scopeForTest(t)
	decode := func(raw string) *Thread {
		h, err := DecodeRead(t.Context(), s, k, "/work", []byte(raw))
		require.NoError(t, err)
		return h
	}
	h := decode(mixedRead)
	user, _ := Cursor(k, "a", "1")
	id, number, err := h.ForkPoint(user)
	require.That(t, err == nil && id == "a" && number == 1, id, number, err)
	invalid := decode(strings.Replace(mixedRead, `"status":"failed"`, `"status":"completed"`, 1))
	failed, _ := Cursor(k, "b", "1")
	_, _, err = invalid.ForkPoint(failed)
	require.That(t, errors.Is(err, driver.ErrForkIncompleteReply), err)

	// Native turn IDs may match even if the selected user message changed.
	changed := decode(strings.Replace(mixedRead, "question", "different", 1))
	require.That(t, !h.MatchesFork(changed, "b"), "changed prefix accepted")
}

func TestProjection(t *testing.T) {
	s, k := scopeForTest(t)
	h, e := DecodeRead(t.Context(), s, k, "/work", []byte(mixedRead))
	require.NoError(t, e)
	full, e := h.Project(driver.Span{})
	require.NoError(t, e)
	require.Thatf(t, len(full.Items) == 9 && len(full.ItemEntries) == len(full.Items) && full.MessageCount == 9 && len(full.History.Records) == 9 && full.History.Compacted, "projection count=%d", full.MessageCount)
	for n, r := range full.History.Records {
		v := full.Items[n]
		require.Thatf(t, r.ID == full.ItemEntries[n] && v.ID == r.ID && v.MessageIndex == n+1 && (n == 0 || r.Parent == full.Items[n-1].ID), "unstable ownership at %d", n)
	}
	require.That(t, full.Items[0].Images[0].Data == "YWJj" && strings.Contains(full.Items[0].Text, "[local image]") && full.History.Records[0].Text == "question" && full.Items[1].Thinking == "summary" && full.History.Records[1].Text == "", "image or reasoning projection")
	v := full.Items[2]
	require.That(t, v.ToolID == v.ID && v.HasResult && v.Text == "output" && string(v.Arguments) == `{"command":"pwd"}` && full.History.Records[2].Text == "", "tool projection")
	require.That(t, full.Items[5].Error && strings.Contains(string(full.Items[5].Arguments), "+new") && full.Items[8].Error && full.Items[8].Text == "Codex turn error", "error/file projection")
	serialized, _ := json.Marshal(full)
	require.That(t, !strings.Contains(string(serialized), "private") && !strings.Contains(string(serialized), "/not-read"), "hidden fields leaked")
	one, _ := Cursor(k, "a", "1")
	other, _ := Cursor(k, "b", "1")
	require.That(t, one != other && one == full.Items[0].ID && other == full.Items[4].ID, "turn/item id collapsed")
	id, _ := Cursor(k, "a", "4")
	first, e := h.Project(driver.Span{Through: id})
	require.That(t, e == nil && !first.History.Compacted && first.History.Fingerprint != h.RootFingerprint(), e)
	span := driver.Span{After: one, Through: id, Fingerprint: first.History.Fingerprint}
	for _, tc := range []struct {
		old, new string
		valid    bool
	}{{"+new", "+later", true}, {"output", "drift", false}, {"parent", "different", false}, {`"text":"answer"`, `"text":"different"`, false}, {`"id":"3","type":"commandExecution"`, `"type":"commandExecution", "id":"3"`, true}} {
		wire := strings.Replace(mixedRead, tc.old, tc.new, 1)
		h2, e := DecodeRead(t.Context(), s, k, "/work", []byte(wire))
		require.NoError(t, e)
		p, e := h2.Project(span)
		require.Thatf(t, (e == nil) == tc.valid, "fixed span after %s: %v", tc.old, e)
		require.That(t, e != nil || (len(p.Items) == 3 && p.Items[0].MessageIndex == 1 && p.History.Records[0].Parent == one), "interval/parent mismatch")
	}
	for _, bad := range []driver.Span{{After: other, Through: id}, {After: "missing"}, {Through: "unknown"}, {Fingerprint: first.History.Fingerprint}} {
		_, e := h.Project(bad)
		require.That(t, errors.Is(e, driver.ErrHistory), "did not reject", bad)
	}
	full.Items[0].Images[0].Data = "bad"
	full.Items[2].Arguments[0] = 'z'
	again, _ := h.Project(driver.Span{})
	require.That(t, again.Items[0].Images[0].Data == "YWJj" && again.Items[2].Arguments[0] == '{', "aliased projection")
}
func TestIncompleteRead(t *testing.T) {
	s, k := scopeForTest(t)
	for _, tc := range []struct{ from, to string }{
		{`"itemsView":"full"`, `"itemsView":"summary"`},
		{`"itemsView":"full"`, `"itemsView":"notLoaded"`},
		{`"itemsView":"full"`, `"itemsView":null`},
		{`"id":"b"`, `"id":"a"`},
		{`"id":"3","type":"commandExecution"`, `"id":"2","type":"commandExecution"`},
		{`"cwd":"/work"`, `"cwd":"/work/.."`},
		{`"id":"th"`, `"id":"other"`},
		{`"type":"text","text":"question"`, `"type":"text"`},
		{`"status":"completed"`, `"status":"unknown"`},
		{`"id":"th"`, `"id":"other","id":"th"`},
		{`"sessionId":"tree"`, `"sessionId":"other","SessionId":"tree"`},
	} {
		raw := strings.Replace(mixedRead, tc.from, tc.to, 1)
		if _, e := DecodeRead(t.Context(), s, k, "/work", []byte(raw)); !errors.Is(e, driver.ErrHistory) {
			t.Errorf("accepted %s", tc.to)
		}
	}
	p := strings.Replace(mixedRead, `"turns":`, `"historyMode":"paginated","turns":`, 1)
	_, e := DecodeRead(t.Context(), s, k, "/work", []byte(p))
	require.That(t, errors.Is(e, driver.ErrHistory), "unhydrated paginated read")
	_, e = DecodeHydrated(t.Context(), s, k, "/work", []byte(p))
	require.NoError(t, e)
	const empty = `{"thread":{"id":"th","cwd":"/work","sessionId":"tree","turns":[]}}`
	h, e := DecodeRead(t.Context(), s, k, "/work", []byte(empty))
	require.NoError(t, e)
	v, e := h.Project(driver.Span{})
	require.That(t, e == nil && len(v.Items) == 0 && v.History.Through == "" && h.RootFingerprint() == v.History.Fingerprint, "empty read")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, e = DecodeRead(ctx, s, k, "/work", []byte(empty))
	require.That(t, errors.Is(e, context.Canceled), e)
	wrong := k
	wrong.Namespace = "other"
	_, e = DecodeRead(t.Context(), s, wrong, "/work", []byte(empty))
	require.That(t, errors.Is(e, ErrOwnership), e)
}
func TestScopeIdentity(t *testing.T) {
	s, k := scopeForTest(t)
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(s.Root(), alias))
	a, e := NewScope(alias, "")
	require.That(t, e == nil && a.Namespace() == s.Namespace(), "alias changed scope", e)
	require.NoError(t, os.Chmod(filepath.Dir(alias), 0777))
	_, e = NewScope(alias, "")
	require.That(t, e != nil, "trusted an alias in an untrusted directory")
	foreign, e := NewScope(s.Root(), "other-account")
	require.That(t, e == nil && foreign.Check(k) != nil, "account alias accepted")
	require.NoError(t, os.Rename(s.Root(), s.Root()+"-old"))
	require.NoError(t, os.Mkdir(s.Root(), 0700))
	require.That(t, s.Check(k) != nil, "replaced root accepted")
	require.NoError(t, os.Chmod(s.Root(), 0777))
	_, e = NewScope(s.Root(), "")
	require.That(t, e != nil, "unsafe native root accepted")
}

func TestCodexPublicTextForHandoff(t *testing.T) {
	const body = `[{"type":"text","text":"question"},{"type":"image","url":"data:image/png;base64,YWJj"},{"type":"localImage","path":"/not-read"},{"type":"unknown","text":"private"}]`
	w := wireItem{Type: "userMessage", Content: json.RawMessage(body)}
	_, role, text, err := w.project("user")
	require.That(t, err == nil && role == "user" && text == "question", "unexpected user history", role, text, err)
	answer, private := "answer", "private"
	var reply wireItem
	require.NoError(t, json.Unmarshal([]byte(`{"type":"agentMessage","text":"answer","questions":[{"title":"private","options":["private"]}]}`), &reply))
	_, role, text, err = reply.project("assistant")
	require.That(t, err == nil && role == "assistant" && text == answer, "unexpected assistant history", role, text, err)
	for _, item := range []wireItem{
		{Type: "reasoning", Summary: []string{private}},
		{Type: "commandExecution", Command: &private, AggregatedOutput: &private, Status: "completed"},
		{Type: "collabAgentToolCall", Text: &private},
		{Type: "contextCompaction", Text: &private},
		{Type: "plan", Text: &private},
	} {
		_, role, text, err = item.project("other")
		require.That(t, err == nil && role != "user" && role != "assistant" && text == "", "unexpected public text", item.Type, role, text, err)
	}
}

func TestOpaqueItemsShowOnlyTypeAndPosition(t *testing.T) {
	s, k := scopeForTest(t)
	const body = `{"thread":{"id":"th","sessionId":"tree","cwd":"/work","turns":[{"id":"t","status":"completed","items":[
	{"id":"u","type":"userMessage","content":[{"type":"text","text":"public"}]},
	{"id":"opaque1","type":"futureType","text":"private value"},
	{"id":"opaque2","type":"unknown","nested":{"x":"sensitive"}},
	{"id":"plan","type":"plan","text":"Visible plan"},
	{"id":"reply","type":"agentMessage","text":"Answer"}]}]}}`
	h, err := DecodeRead(t.Context(), s, k, "/work", []byte(body))
	require.NoError(t, err)
	p, err := h.Project(driver.Span{})
	require.NoError(t, err)
	require.That(t, len(p.Items) == 5 && len(p.ItemEntries) == 5 && len(p.History.Records) == 5 && p.MessageCount == 5)
	require.That(t, p.Items[3].Text == "Visible plan" && p.Items[3].Role == "custom" && p.Items[3].MessageIndex == 4 && p.Items[4].Text == "Answer")
	require.That(t, p.Items[1].Text == "[unsupported Codex item] · futureType · 2/5" && p.Items[2].Text == "[unsupported Codex item] · unknown · 3/5")
	require.That(t, p.History.Records[1].Role == "other" && p.History.Records[1].Text == "")
	visible, _ := json.Marshal(p)
	for _, hidden := range []string{"private value", "sensitive", "opaque1"} {
		require.That(t, !strings.Contains(string(visible), hidden), hidden)
	}
	span := driver.Span{After: p.History.Records[0].ID, Through: p.History.Records[2].ID}
	opaque, err := h.Project(span)
	require.NoError(t, err)
	require.That(t, len(opaque.Items) == 2 && len(opaque.ItemEntries) == 2 && opaque.Items[0].Text == p.Items[1].Text && len(opaque.History.Records) == 2 && opaque.MessageCount == 2)
	for _, kind := range []string{"/secret.cfg", "sk-test-private", "hello world", strings.Repeat("a", 65)} {
		w := wireItem{Type: kind}
		item, _, _, err := w.project("id")
		require.That(t, err == nil && item.Text == "[unsupported Codex item]", item)
	}
	span.Fingerprint = opaque.History.Fingerprint
	changed, err := DecodeRead(t.Context(), s, k, "/work", []byte(strings.Replace(body, "private value", "edit", 1)))
	require.NoError(t, err)
	_, err = changed.Project(span)
	require.That(t, errors.Is(err, driver.ErrHistory), "a rewrite of an opaque item must invalidate the prefix")

	// Single-pass unmarshal must still tolerate arbitrary field shapes on opaque
	// variants while rejecting type-mismatched fields on known variants.
	opaqueTypes := `{"thread":{"id":"th","sessionId":"tree","cwd":"/work","turns":[{"id":"t","status":"completed","items":[` +
		`{"id":"o1","type":"futureVariant","text":123,"error":"string-err","summary":true,"questions":"bad"}` +
		`]}]}}`
	hOpaque, err := DecodeRead(t.Context(), s, k, "/work", []byte(opaqueTypes))
	require.NoError(t, err)
	pOpaque, err := hOpaque.Project(driver.Span{})
	require.NoError(t, err)
	require.That(t, len(pOpaque.Items) == 1 && pOpaque.Items[0].Text == "[unsupported Codex item] · futureVariant · 1/1", pOpaque.Items)

	for _, badKnown := range []string{
		`{"id":"k1","type":"agentMessage","text":123}`,
		`{"id":"k2","type":"commandExecution","command":"ls","status":"completed","error":"not-an-object"}`,
		`{"id":"k3","type":"reasoning","summary":"not-an-array"}`,
	} {
		doc := `{"thread":{"id":"th","sessionId":"tree","cwd":"/work","turns":[{"id":"t","status":"completed","items":[` + badKnown + `]}]}}`
		_, err := DecodeRead(t.Context(), s, k, "/work", []byte(doc))
		require.That(t, errors.Is(err, driver.ErrHistory), "accepted type-mismatched known item", badKnown, err)
	}
}

func BenchmarkDecodeRead(b *testing.B) {
	s, k := scopeForTest(b)
	var turns []string
	for i := range 25 {
		turns = append(turns, fmt.Sprintf(
			`{"id":"t%d","status":"completed","itemsView":"full","items":[`+
				`{"id":"u%d","type":"userMessage","content":[{"type":"text","text":"implement feature %d"}]},`+
				`{"id":"r%d","type":"reasoning","summary":["thinking step %d"]},`+
				`{"id":"c%d","type":"commandExecution","command":"go test ./...","cwd":"/work","commandActions":[],"status":"completed","aggregatedOutput":"ok all packages","exitCode":0},`+
				`{"id":"f%d","type":"fileChange","status":"completed","changes":[{"path":"main.go","diff":"+line %d","kind":{"type":"update"}}]},`+
				`{"id":"a%d","type":"agentMessage","text":"completed feature %d cleanly."}`+
				`]}`,
			i, i, i, i, i, i, i, i, i, i,
		))
	}
	raw := []byte(`{"thread":{"id":"th","sessionId":"tree","cwd":"/work","turns":[` + strings.Join(turns, ",") + `]}}`)
	ctx := b.Context()
	b.ResetTimer()
	for b.Loop() {
		h, err := DecodeRead(ctx, s, k, "/work", raw)
		if err != nil || h.LastTurn() != "t24" {
			b.Fatalf("DecodeRead: err=%v", err)
		}
	}
}
