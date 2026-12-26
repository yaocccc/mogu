package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

var codexScanNow = time.Date(2026, 5, 12, 0, 5, 0, 0, time.FixedZone("test", 8*3600))

func codexLine(at time.Time, kind, payload string) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":%q,"payload":%s}`+"\n", at.UTC().Format(time.RFC3339Nano), kind, payload)
}

func codexScan(t *testing.T, raw string) session.ActivityFile {
	t.Helper()
	w := session.NewActivityWindow(codexScanNow)
	f, err := codexActivity(nil).Read(t.Context(), "", strings.NewReader(raw), session.ActivityRange{Zone: codexScanNow.Location(), Start: session.ActivityDay(w.Start), Today: session.ActivityDay(codexScanNow)})
	require.NoError(t, err)
	return f
}

func codexCounts(t *testing.T, files ...session.ActivityFile) *session.DashboardStats {
	t.Helper()
	data := map[string]session.ActivityFile{}
	for i, f := range files {
		data[fmt.Sprint(i)] = f
	}
	s, err := session.CountActivity(t.Context(), data, codexScanNow)
	require.NoError(t, err)
	return s
}

func TestCodexActivityLegacy(t *testing.T) {
	t.Parallel()
	now := codexScanNow
	row := func(kind, payload string) string { return codexLine(now, kind, payload) }
	raw := row("session_meta", `{"id":"thread","cwd":"/work","base_instructions":{"text":"secret"}}`) +
		row("turn_context", `{"turn_id":"turn","model":"test-model"}`) +
		row("response_item", `{"type":"message","role":"user"}`) +
		row("event_msg", `{"type":"user_message","message":"secret"}`) +
		row("response_item", `{"type":"function_call","arguments":"secret"}`) +
		row("response_item", `{"type":"function_call_output"}`) +
		row("event_msg", `{"type":"agent_message","message":"secret"}`)
	tokens := func(total int) string {
		return row("event_msg", fmt.Sprintf(`{"type":"token_count","info":{"total_token_usage":{"total_tokens":%d},"last_token_usage":{"input_tokens":50,"cached_input_tokens":12,"cache_write_input_tokens":2,"output_tokens":8,"reasoning_output_tokens":3,"total_tokens":58}}}`, total))
	}
	first := codexScan(t, raw+tokens(58))
	f := codexScan(t, raw+tokens(58)+tokens(58)+tokens(116)+tokens(58))
	require.Thatf(t, f.ID == "thread" && f.CWD == "/work" && len(f.Prompts) == 1 && f.Prompts[0].Day == session.ActivityDay(now) && f.FutureDay == math.MaxInt, "metadata/prompts: %+v", f)
	// A growing rollout must preserve identities already observed by the ledger.
	s := codexCounts(t, first, f)
	require.Thatf(t, s.TodayTurns == 1 && s.TodayTools == 1 && s.TodaySessions == 1 && s.TodayProjects == 1 && reflect.DeepEqual(s.Models, []session.ActivityCount{{Name: "test-model", Count: 2}}) && s.Input == 72 && s.Output == 16 && s.CacheRead == 24 && s.CacheWrite == 4 && s.TokenKnown == session.AllTokenFields, "wrong response/usage accounting: %+v", s)
	obs, err := session.ObservedEvents(t.Context(), "private-path", f)
	require.NoError(t, err)
	for _, o := range obs {
		b, err := json.Marshal(o)
		require.Thatf(t, err == nil && !(strings.Contains(string(b), "secret")) && !(strings.Contains(string(b), "thread")) && !(strings.Contains(string(b), "private-path")), "unexpected ledger data: %s, %v", b, err)
	}
}

func TestCodexActivityPaginatedFork(t *testing.T) {
	t.Parallel()
	now := codexScanNow
	row := func(kind, payload string) string { return codexLine(now, kind, payload) }
	raw := row("session_meta", `{"id":"child","cwd":"/work","forked_from_id":"parent","forked_from_ordinal_exclusive":20}`) +
		codexLine(now.Add(-time.Minute), "event_msg", `{"type":"user_message"}`) +
		`{"ordinal":19,"timestamp":"2026-05-11T16:05:00Z","type":"event_msg","payload":{"type":"user_message"}}` + "\n" +
		row("event_msg", `{"type":"item_completed","thread_id":"parent","item":{"type":"UserMessage"}}`) +
		row("turn_context", `{"turn_id":"after","model":"model"}`) +
		row("event_msg", `{"type":"item_completed","thread_id":"child","item":{"type":"UserMessage"}}`) +
		row("token_usage_record", `{"thread_id":"child","model":"model","usage":{"input_tokens":10,"cached_input_tokens":4,"output_tokens":3},"thread_token_usage":{"total_tokens":423}}`) +
		row("event_msg", `{"type":"token_count","info":{"last_token_usage":{"input_tokens":10,"cached_input_tokens":4,"output_tokens":3},"total_token_usage":{"total_tokens":423}}}`) +
		row("event_msg", `{"type":"item_completed","thread_id":"child","item":{"type":"AgentMessage"}}`)
	s := codexCounts(t, codexScan(t, raw))
	require.Thatf(t, s.TodayTurns == 1 && s.Input == 6 && s.Output == 3 && s.CacheRead == 4 && s.CacheWrite == 0 && reflect.DeepEqual(s.Models, []session.ActivityCount{{Name: "model", Count: 1}}), "inherited work or repeated usage: %+v", s)
}

func TestCodexActivityCopiedTurnAndUnmeteredReply(t *testing.T) {
	t.Parallel()
	row := func(kind, payload string) string { return codexLine(codexScanNow, kind, payload) }
	common := row("turn_context", `{"turn_id":"original","model":"model"}`) +
		row("event_msg", `{"type":"user_message"}`) +
		row("event_msg", `{"type":"agent_message"}`)
	child := row("turn_context", `{"turn_id":"branch","model":"model"}`) +
		row("event_msg", `{"type":"user_message"}`) +
		row("event_msg", `{"type":"token_count","info":{"last_token_usage":{"output_tokens":6}}}`) +
		row("event_msg", `{"type":"token_count","info":{"last_token_usage":{"output_tokens":6}}}`)
	parentFile := codexScan(t, row("session_meta", `{"id":"parent"}`)+common)
	childFile := codexScan(t, row("session_meta", `{"id":"child","forked_from_id":"parent"}`)+common+child)
	s := codexCounts(t, parentFile, childFile)
	require.Thatf(t, s.TodayTurns == 2 && s.TodaySessions == 2 && s.TokenKnown == session.TokenOutput && s.Output == 6 && reflect.DeepEqual(s.Models, []session.ActivityCount{{Name: "model", Count: 2}}), "copied prefix or unknown token fields counted: %+v", s)
}

func TestCodexActivityChildSettingsBoundary(t *testing.T) {
	t.Parallel()
	// The recorder restamps copied events and appends child settings once
	// the inherited prefix ends. Later settings must not hide local turns.
	now := codexScanNow
	settings := codexLine(now, "event_msg", `{"type":"thread_settings_applied","thread_id":"child"}`)
	raw := codexLine(now.Add(-time.Minute), "session_meta", `{"id":"child","forked_from_id":"parent","cli_version":"0.177.1"}`) +
		codexLine(now, "event_msg", `{"type":"thread_settings_applied","thread_id":"parent"}`) +
		codexLine(now, "event_msg", `{"type":"user_message"}`) +
		codexLine(now, "response_item", `{"type":"function_call"}`) +
		codexLine(now, "event_msg", `{"type":"token_count","info":{"total_token_usage":{"output_tokens":8},"last_token_usage":{"output_tokens":8}}}`) +
		settings + codexLine(now, "turn_context", `{"turn_id":"branch","model":"m"}`) +
		codexLine(now, "event_msg", `{"type":"user_message"}`) +
		codexLine(now, "event_msg", `{"type":"token_count","info":{"total_token_usage":{"output_tokens":11}}}`) + settings
	s := codexCounts(t, codexScan(t, raw))
	require.Thatf(t, s.TodayTurns == 1 && s.TodayTools == 0 && s.Output == 3 && reflect.DeepEqual(s.Models, []session.ActivityCount{{Name: "m", Count: 1}}), "copied prefix counted without the parent file: %+v", s)
}

func TestCodexActivityWindowsAndPartialRecords(t *testing.T) {
	t.Parallel()
	now := codexScanNow
	start := session.NewActivityWindow(now).Start
	old := start.Add(-time.Second)
	future := now.AddDate(0, 0, 1)
	const prompt = `{"type":"user_message"}`
	raw := codexLine(old, "session_meta", `{"id":"t","cwd":"/work"}`) +
		codexLine(old, "event_msg", prompt) + codexLine(start, "event_msg", prompt) +
		codexLine(now.Add(-10*time.Minute), "event_msg", prompt) +
		codexLine(now.AddDate(0, 0, -8), "event_msg", `{"type":"token_count","info":{"total_token_usage":{"input_tokens":20,"output_tokens":10,"cached_input_tokens":10}}}`) +
		"not-json\n" + codexLine(now, "event_msg", `{"type":"token_count","info":null}`) +
		codexLine(now, "response_item", `{"type":"function_call_output","output":"`+strings.Repeat("x", 2<<20)+`"}`) +
		codexLine(now, "event_msg", `{"type":"token_count","info":{"total_token_usage":{"input_tokens":25,"output_tokens":12,"cached_input_tokens":12}}}`) +
		codexLine(now, "event_msg", prompt) + codexLine(future, "event_msg", prompt) + `{"type":"event_msg","payload":`
	f := codexScan(t, raw)
	s := codexCounts(t, f)
	require.Thatf(t, len(f.Prompts) == 3 && f.FutureDay == session.ActivityDay(future) && s.TodayTurns == 1 && s.Input == 3 && s.Output == 2 && s.CacheRead == 2, "unexpected window or usage delta: %+v, %+v", f, s)
	bad := codexScan(t, codexLine(now, "session_meta", `{}`)+codexLine(now, "event_msg", prompt))
	require.Thatf(t, len(bad.Prompts) == 0, "missing session identity: %+v", bad)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := codexActivity(nil).Read(ctx, "", strings.NewReader(raw), session.ActivityRange{Zone: now.Location(), Start: session.ActivityDay(start), Today: session.ActivityDay(now)})
	require.Thatf(t, errors.Is(err, context.Canceled), "cancellation ignored: %v", err)
}
