package session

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
)

var codexScanNow = time.Date(2026, 5, 12, 0, 5, 0, 0, time.FixedZone("test", 8*3600))

func codexLine(at time.Time, kind, payload string) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":%q,"payload":%s}`+"\n", at.UTC().Format(time.RFC3339Nano), kind, payload)
}

func codexScan(t *testing.T, raw string) activityFile {
	t.Helper()
	w := NewActivityWindow(codexScanNow)
	f, err := readCodexActivityFile(t.Context(), strings.NewReader(raw), codexScanNow.Location(), activityDay(w.Start), activityDay(codexScanNow))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func codexCounts(t *testing.T, files ...activityFile) *DashboardStats {
	t.Helper()
	w := NewActivityWindow(codexScanNow)
	c := ActivityCache{files: map[string]activityFile{}, start: activityDay(w.Start)}
	for i, f := range files {
		c.files[fmt.Sprint(i)] = f
	}
	if err := c.countActivity(t.Context(), &w, codexScanNow); err != nil {
		t.Fatal(err)
	}
	return w.Stats
}

func TestCodexActivityLegacy(t *testing.T) {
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
	if f.id != "thread" || f.cwd != "/work" || len(f.prompts) != 1 || f.prompts[0].day != activityDay(now) || f.futureDay != math.MaxInt {
		t.Fatalf("metadata/prompts: %+v", f)
	}
	// A growing rollout must preserve identities already observed by the ledger.
	s := codexCounts(t, first, f)
	if s.TodayTurns != 1 || s.TodayTools != 1 || s.TodaySessions != 1 || s.TodayProjects != 1 || !reflect.DeepEqual(s.Models, []ActivityCount{{"test-model", 2}}) ||
		s.Input != 72 || s.Output != 16 || s.CacheRead != 24 || s.CacheWrite != 4 || s.TokenKnown != AllTokenFields {
		t.Fatalf("wrong response/usage accounting: %+v", s)
	}
	obs, err := (ActivityCache{files: map[string]activityFile{"private-path": f}}).observations(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range obs {
		for _, o := range day {
			b, err := json.Marshal(o.e)
			if err != nil || strings.Contains(string(b), "secret") || strings.Contains(string(b), "thread") || strings.Contains(string(b), "private-path") {
				t.Fatalf("unexpected ledger data: %s, %v", b, err)
			}
		}
	}
}

func TestCodexActivityPaginatedFork(t *testing.T) {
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
	if s.TodayTurns != 1 || s.Input != 6 || s.Output != 3 || s.CacheRead != 4 || s.CacheWrite != 0 || !reflect.DeepEqual(s.Models, []ActivityCount{{"model", 1}}) {
		t.Fatalf("inherited work or repeated usage: %+v", s)
	}
}

func TestCodexActivityCopiedTurnAndUnmeteredReply(t *testing.T) {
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
	if s.TodayTurns != 2 || s.TodaySessions != 2 || s.TokenKnown != TokenOutput || s.Output != 6 || !reflect.DeepEqual(s.Models, []ActivityCount{{"model", 2}}) {
		t.Fatalf("copied prefix or unknown token fields counted: %+v", s)
	}
}

func TestCodexActivityChildSettingsBoundary(t *testing.T) {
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
	if s.TodayTurns != 1 || s.TodayTools != 0 || s.Output != 3 || !reflect.DeepEqual(s.Models, []ActivityCount{{"m", 1}}) {
		t.Fatalf("copied prefix counted without the parent file: %+v", s)
	}
}

func TestCodexActivityWindowsAndPartialRecords(t *testing.T) {
	now := codexScanNow
	start := NewActivityWindow(now).Start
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
	if len(f.prompts) != 3 || f.futureDay != activityDay(future) || s.TodayTurns != 1 || s.Input != 3 || s.Output != 2 || s.CacheRead != 2 {
		t.Fatalf("unexpected window or usage delta: %+v, %+v", f, s)
	}
	if bad := codexScan(t, codexLine(now, "session_meta", `{}`)+codexLine(now, "event_msg", prompt)); len(bad.prompts) != 0 {
		t.Fatalf("missing session identity: %+v", bad)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readCodexActivityFile(ctx, strings.NewReader(raw), now.Location(), activityDay(start), activityDay(now)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation ignored: %v", err)
	}
}
