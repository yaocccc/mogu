package daemon

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/require"
)

// The following prefix tests exercise the pre-v8 segmented writer, not the current Markdown exporter.
func TestLegacySelection(t *testing.T) {
	rows := []legacyRecord{
		{"A", "user", "任务", true, false},
		{"A", "assistant", strings.Repeat("x", 350), true, false},
		{"A", "user", "constraint", true, true},
		{"B", "tool", "secret", true, false},
		{"B", "assistant", "recent", true, false},
	}
	p, err := legacyPrefix(rows, nil, 330)
	require.That(t, err == nil && len(p.Prefix) <= 330 && !strings.Contains(p.Prefix, "secret") &&
		slices.Equal(p.Included, []catalog.SeqRange{{First: 1, Last: 1}, {First: 3, Last: 3}, {First: 5, Last: 5}}) &&
		slices.Equal(p.Omitted, []catalog.SeqRange{{First: 2, Last: 2}, {First: 4, Last: 4}}), p, err)
	_, err = legacyPrefix(rows, nil, 1)
	require.That(t, err == handoff.ErrBudget, err)
	_, err = legacyPrefix(rows, []bool{true, true, true, true, true}, 1)
	require.NoError(t, err)
}

func TestLegacyHandoffDisclosure(t *testing.T) {
	task := "Revise the example:\n```go\nprintln(2)\n```\n" + strings.Repeat("one safe requirement\n", 10)
	rows := []legacyRecord{{"pi", "user", task, true, true}}
	p, err := legacyPrefix(rows, nil, 2048)
	require.That(t, err == nil && strings.Contains(p.Prefix, `\n`+"```go"+`\nprintln(2)\n`), "incomplete record", err)
	_, err = legacyPrefix(rows, nil, len(task)-1)
	require.That(t, errors.Is(err, handoff.ErrBudget), "oversize task did not stop handoff")

	const id = "0123456789abcdef0123456789abcdef"
	text := "待结算 · Codex · gpt-6.3-astra · " + id + " 查询回执\n" +
		"Pending · Codex · gpt-6.3-astra · " + id + " Check receipt\n" +
		"操作失败：handoff_credential_material"
	p, err = legacyPrefix([]legacyRecord{{"codex", "user", text, true, true}}, nil, 2048)
	require.Thatf(t, err == nil && !strings.Contains(p.Prefix, id) && strings.Contains(p.Prefix, string(handoff.UnsafeCredentials)), "bad diagnostic export: %v", err)
}

func TestPrivateAssistantHistoryIsOmitted(t *testing.T) {
	for _, text := range []string{
		"正在检查凭据是否误报。",
		"Authorization: Bearer fixture-value",
		"curl -u 'name:two words' example.test",
		"redis-cli -a 'two words' ping",
		"mysql -p example and repeat example",
		strings.Repeat("a", 40),
	} {
		out, allowed, required, reason := handoff.LegacyExportText("assistant", text)
		require.That(t, out == "" && !allowed && !required && reason == handoff.UnsafeCredentials, "sensitive assistant text must be private and optional")
		records := []legacyRecord{
			{Source: "cx", Role: "user", Text: "keep tests", PublicText: true, Required: true},
			{Source: "cx", Role: "assistant", Text: text, PublicText: true},
			{Source: "cx", Role: "user", Text: "preserve API", PublicText: true, Required: true},
		}
		plan, err := legacyPrefix(records, nil, 2048)
		require.That(t, err == nil && !strings.Contains(plan.Prefix, text) && !strings.Contains(plan.Prefix, "assistant") &&
			strings.Contains(plan.Prefix, "keep tests") && strings.Contains(plan.Prefix, "preserve API") &&
			strings.Contains(plan.Prefix, legacyMissing) && len(plan.Omitted) == 1 && plan.Omitted[0] == (catalog.SeqRange{First: 2, Last: 2}), "unsafe or incomplete excerpt", err)
		records[1].Required = true
		_, err = legacyPrefix(records, nil, 2048)
		require.That(t, err == handoff.UnsafeCredentials, "silently dropped a required record", err)
		out, allowed, required, err = handoff.LegacyExportText("user", text)
		require.That(t, out == "" && !allowed && required && err == handoff.UnsafeCredentials, "required user constraint no longer blocks export")
	}
}

func TestHandoffOptionalPrivateReplies(t *testing.T) {
	for kind, export := range map[string]driver.HandoffExport{"pi": &pi.Driver{}, "codex": &codex.Driver{}} {
		t.Run(kind, func(t *testing.T) {
			key := driver.NativeKey{Kind: kind}
			const private = "API_KEY=fixture-must-stay-local"
			rows := []driver.Record{
				{Role: "user", Text: "keep the original API"},
				{Role: "assistant", Text: "检查是否有凭据泄露。"},
				{Role: "assistant", Text: private},
				{Role: "user", Text: "操作失败：handoff_credential_material"},
				{Role: "assistant", Text: "tests passed"},
			}
			var records []legacyRecord
			for i, row := range rows {
				record, err := handoffRecord(export, key, kind, i+1, row)
				require.That(t, err == nil && (record.PublicText || (record.Text == "" && !record.Required)), "unexpected disclosure decision", i, err)
				records = append(records, record)
			}
			tr := nativeTransfer{resume: &key}
			tr.ledger.Budget = handoff.DefaultBudget
			require.NoError(t, tr.planHistory(Config{}, records, []bool{true, false, false, false, false}, nil))
			require.That(t, tr.fresh != nil && strings.Contains(tr.fresh.Prefix, rows[0].Text) &&
				!strings.Contains(tr.prefix.Prefix, rows[0].Text), "incorrect coverage on resume or fresh target")
			for _, p := range []legacyPlan{tr.prefix, *tr.fresh} {
				require.That(t, len(p.Omitted) == 1 && p.Omitted[0] == (catalog.SeqRange{First: 2, Last: 3}) && !(strings.Contains(p.Prefix, "凭据")) && !(strings.Contains(p.Prefix, "fixture-must-stay-local")) && strings.Contains(p.Prefix, rows[3].Text) && strings.Contains(p.Prefix, rows[4].Text), "incorrectly disclosed or omitted history")
			}
			blocked, err := handoffRecord(export, key, kind, 6, driver.Record{Role: "user", Text: private})
			require.That(t, err == handoff.UnsafeCredentials && blocked.Required && !blocked.PublicText && blocked.Text == "",
				"unsafe required history did not block the transfer")
		})
	}
}

func TestAdaptiveHandoffBudget(t *testing.T) {
	cfg := Config{BackendConfigs: []BackendConfig{}}
	_, err := configureBackends(&cfg)
	require.NoError(t, err)
	records := []legacyRecord{
		{Source: "cx", Role: "user", Text: "first task", PublicText: true, Required: true},
		{Source: "cx", Role: "assistant", Text: strings.Repeat("optional ", 4500), PublicText: true},
	}
	p, e := cfg.buildHandoff(records, nil, cfg.HandoffBytes)
	require.That(t, e == nil && len(p.Prefix) <= handoff.DefaultBudget && len(p.Omitted) == 1, "expanded for optional data", e)
	records[1].Role = "user"
	records[1].Required = true
	records[1].Text = strings.Repeat("保持这个约束。", 1900)
	p, e = cfg.buildHandoff(records, nil, cfg.HandoffBytes)
	require.That(t, e == nil && strings.Contains(p.Prefix, records[1].Text) && len(p.Prefix) <= cfg.HandoffBytes, "lost required context", e)
	for _, limit := range []int{16384, 32768} {
		_, err := cfg.buildHandoff(records, nil, limit)
		require.That(t, errors.Is(err, handoff.ErrBudget), "exceeded model budget")
	}
	explicit := Config{BackendConfigs: []BackendConfig{}, HandoffBytes: 16384}
	_, err = configureBackends(&explicit)
	require.NoError(t, err)
	_, err = explicit.buildHandoff(records, nil, explicit.HandoffBytes)
	require.That(t, err == handoff.ErrBudget, "overrode configured limit", err)
}

func TestHandoffCoveredPrivateHistory(t *testing.T) {
	key := driver.NativeKey{Kind: "pi", ID: "old"}
	tr := nativeTransfer{resume: &key}
	tr.ledger.Budget = handoff.DefaultBudget
	records := []legacyRecord{
		{Role: "user", Source: "pi", Required: true},
		{Role: "user", Source: "cx", Text: "continue", PublicText: true, Required: true},
	}
	rejected := []rejectedRecord{{0, handoff.UnsafeCredentials}}
	require.NoError(t, tr.planHistory(Config{}, records, []bool{true, false}, rejected))
	require.That(t, tr.fresh == nil && strings.Contains(tr.prefix.Prefix, "continue") && len(tr.ledger.Included) == 1 &&
		tr.ledger.Included[0].First == 2, "unsafe full rebuild or wrong delta", tr.ledger.Included)
	e := tr.planHistory(Config{}, records, []bool{false, false}, rejected)
	require.That(t, e == handoff.UnsafeCredentials, "allowed unverified coverage", e)
}

func TestHandoffStatusWhileIdle(t *testing.T) {
	h := &handle{logicalID: "l"}
	h.routes.deliveryChecked = true
	h.routes.presentation = presentationCache{key: presentationKey{id: "l"}, cwdOK: true}
	h.routes.paused = true
	sw, intents := h.routePresentation()
	require.That(t, sw == "" && len(intents) == 0, "initial check", sw, intents)
	h.routes.presentation.ready = true
	if sw, _ := h.routePresentation(); sw != "" {
		t.Fatal("empty paused queue looked blocked", sw)
	}
	h.routes.queue = []*routeInput{{}}
	if sw, _ := h.routePresentation(); sw != "blocked" {
		t.Fatal("paused queue", sw)
	}
	h.routes.paused = false
	if sw, _ := h.routePresentation(); sw != "waiting" {
		t.Fatal("waiting queue", sw)
	}
	h.routes.historyGap = true
	if sw, _ := h.routePresentation(); sw != "blocked" {
		t.Fatal("lost actual block", sw)
	}
}

// targetStart authenticates a legacy segment boundary, not a new independent destination.
func TestHandoffTargetSettingsBoundary(t *testing.T) {
	live := driver.History{Through: "settings", Fingerprint: "new", Settings: driver.SettingsPrefix{Last: "settings", BaseFingerprint: "root"}}
	for _, start := range []catalog.Boundary{{}, {Fingerprint: "root"}} {
		got := targetStart("pi", start, live)
		require.That(t, got.Cursor == "" && got.Fingerprint == "root", "fresh or unpermitted Pi target rejected", got)
	}
	require.That(t, targetStart("codex", catalog.Boundary{}, live).Cursor != "", "non-Pi root changed")
	start := catalog.Boundary{Cursor: "sealed", Branch: "active", Fingerprint: "proof"}
	live.Settings.After, live.Settings.BaseFingerprint = start.Cursor, start.Fingerprint
	got := targetStart("pi", start, live)
	require.That(t, got == start, "wrong sealed start", got)
	live.Settings.BaseFingerprint = "changed"
	require.That(t, targetStart("pi", start, live) != start, "ignored rewritten history")
	live.Settings.BaseFingerprint = start.Fingerprint
	live.Records = []driver.Record{{ID: "existing", Role: "user"}}
	require.That(t, targetStart("pi", start, live) != start, "ignored an existing user message")
}
