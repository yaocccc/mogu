package daemon

import (
	"errors"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
)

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
			var records []handoff.Record
			for i, row := range rows {
				record, err := handoffRecord(export, key, kind, int64(i+1), row)
				if err != nil || !record.PublicText && (record.Text != "" || record.Required) {
					t.Fatal("unexpected disclosure decision", i, err)
				}
				records = append(records, record)
			}
			tr := nativeTransfer{resume: &key}
			tr.ledger.Budget = handoff.DefaultBudget
			if err := tr.planHistory(Config{}, records, []bool{true, false, false, false, false}, nil); err != nil {
				t.Fatal(err)
			}
			if tr.fresh == nil || !strings.Contains(tr.fresh.Prefix, rows[0].Text) || strings.Contains(tr.prefix.Prefix, rows[0].Text) {
				t.Fatal("incorrect coverage on resume or fresh target")
			}
			for _, p := range []handoff.Plan{tr.prefix, *tr.fresh} {
				if len(p.Omitted) != 1 || p.Omitted[0] != (handoff.Range{First: 2, Last: 3}) ||
					strings.Contains(p.Prefix, "凭据") || strings.Contains(p.Prefix, "fixture-must-stay-local") ||
					!strings.Contains(p.Prefix, rows[3].Text) || !strings.Contains(p.Prefix, rows[4].Text) {
					t.Fatal("incorrectly disclosed or omitted history")
				}
			}
			blocked, err := handoffRecord(export, key, kind, 6, driver.Record{Role: "user", Text: private})
			if err != handoff.UnsafeCredentials || !blocked.Required || blocked.PublicText || blocked.Text != "" {
				t.Fatal("unsafe required history did not block the transfer")
			}
		})
	}
}

func TestAdaptiveHandoffBudget(t *testing.T) {
	cfg := Config{BackendConfigs: []BackendConfig{}}
	if _, err := configureBackends(&cfg); err != nil {
		t.Fatal(err)
	}
	records := []handoff.Record{
		{Seq: 1, Source: "cx", Role: "user", Text: "first task", PublicText: true, Required: true},
		{Seq: 2, Source: "cx", Role: "assistant", Text: strings.Repeat("optional ", 4500), PublicText: true},
	}
	p, e := cfg.buildHandoff(records, nil, cfg.HandoffBytes)
	if e != nil || len(p.Prefix) > handoff.DefaultBudget || len(p.Omitted) != 1 {
		t.Fatal("expanded for optional data", e)
	}
	records[1].Role = "user"
	records[1].Required = true
	records[1].Text = strings.Repeat("保持这个约束。", 1900)
	p, e = cfg.buildHandoff(records, nil, cfg.HandoffBytes)
	if e != nil || !strings.Contains(p.Prefix, records[1].Text) || len(p.Prefix) > cfg.HandoffBytes {
		t.Fatal("lost required context", e)
	}
	for _, limit := range []int{16384, 32768} {
		if _, err := cfg.buildHandoff(records, nil, limit); !errors.Is(err, handoff.ErrBudget) {
			t.Fatal("exceeded model budget")
		}
	}
	explicit := Config{BackendConfigs: []BackendConfig{}, HandoffBytes: 16384}
	if _, err := configureBackends(&explicit); err != nil {
		t.Fatal(err)
	}
	if _, err := explicit.buildHandoff(records, nil, explicit.HandoffBytes); err != handoff.ErrBudget {
		t.Fatal("overrode configured limit", err)
	}
}

func TestHandoffCoveredPrivateHistory(t *testing.T) {
	key := driver.NativeKey{Kind: "pi", ID: "old"}
	tr := nativeTransfer{resume: &key}
	tr.ledger.Budget = handoff.DefaultBudget
	records := []handoff.Record{
		{Seq: 1, Role: "user", Source: "pi", Required: true},
		{Seq: 2, Role: "user", Source: "cx", Text: "continue", PublicText: true, Required: true},
	}
	rejected := []rejectedRecord{{0, handoff.UnsafeCredentials}}
	if e := tr.planHistory(Config{}, records, []bool{true, false}, rejected); e != nil {
		t.Fatal(e)
	}
	if tr.fresh != nil || !strings.Contains(tr.prefix.Prefix, "continue") || len(tr.ledger.Included) != 1 || tr.ledger.Included[0].First != 2 {
		t.Fatal("unsafe full rebuild or wrong delta", tr.ledger.Included)
	}
	if e := tr.planHistory(Config{}, records, []bool{false, false}, rejected); e != handoff.UnsafeCredentials {
		t.Fatal("allowed unverified coverage", e)
	}
}

func TestHandoffStatusWhileIdle(t *testing.T) {
	h := &handle{logicalID: "l"}
	h.routes.deliveryChecked = true
	h.routes.presentation = presentationCache{key: presentationKey{id: "l"}, cwdOK: true}
	h.routes.paused = true
	if sw, intents := h.routePresentation(); sw != "" || len(intents) > 0 {
		t.Fatal("initial check", sw, intents)
	}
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

func TestHandoffTargetSettingsBoundary(t *testing.T) {
	live := driver.History{Through: "settings", Fingerprint: "new", Settings: driver.SettingsPrefix{Last: "settings", BaseFingerprint: "root"}}
	for _, start := range []catalog.Boundary{{}, {Fingerprint: "root"}} {
		if got := targetStart("pi", start, live); got.Cursor != "" || got.Fingerprint != "root" {
			t.Fatal("fresh or unpermitted Pi target rejected", got)
		}
	}
	if got := targetStart("codex", catalog.Boundary{}, live); got.Cursor == "" {
		t.Fatal("non-Pi root changed")
	}
	start := catalog.Boundary{Cursor: "sealed", Branch: "active", Fingerprint: "proof"}
	live.Settings.After, live.Settings.BaseFingerprint = start.Cursor, start.Fingerprint
	if got := targetStart("pi", start, live); got != start {
		t.Fatal("wrong sealed start", got)
	}
	live.Settings.BaseFingerprint = "changed"
	if got := targetStart("pi", start, live); got == start {
		t.Fatal("ignored rewritten history")
	}
	live.Settings.BaseFingerprint = start.Fingerprint
	live.Records = []driver.Record{{ID: "existing", Role: "user"}}
	if got := targetStart("pi", start, live); got == start {
		t.Fatal("ignored an existing user message")
	}
}
