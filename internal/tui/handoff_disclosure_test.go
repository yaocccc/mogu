package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/view"
)

func TestHandoffDisclosureDividers(t *testing.T) {
	var m Model
	for _, c := range []struct{ role, details, en, zh string }{
		{"user", `{"handoff":{"status":"complete","target":"first","included":{"records":2,"ranges":[[1,2]]}}}`, "First use of target · Included 2 (#1–2) · No omissions in this handoff", "首次使用目标 · 已传递 2 (#1–2) · 本次交接无省略"},
		{"user", `{"handoff":{"status":"excerpted","target":"reused","included":{"records":1,"ranges":[[4,4]]},"omitted":{"records":3,"ranges":[[1,3]]}}}`, "Target reused · Included 1 (#4) · Omitted 3 (#1–3)", "复用目标 · 已传递 1 (#4) · 已省略 3 (#1–3)"},
		{"history_gap", `{"handoff":{"status":"unverified"}}`, "Handoff awaiting verification", "交接待核验"},
	} {
		tab := newTab()
		tab.snapshot.Items = []view.Item{{ID: "opaque", SegmentID: "seg", Source: "test", Role: c.role, Details: json.RawMessage(c.details)}}
		m.opts.Theme.Language = "en"
		if got, _ := m.historyDisplayItems(tab); len(got) != 2 || !strings.Contains(got[0].Text, c.en) {
			t.Fatalf("missing divider: %+v", got)
		}
		m.opts.Theme.Language = "zh"
		if got, _ := m.historyDisplayItems(tab); !strings.Contains(got[0].Text, c.zh) {
			t.Fatal(got[0].Text)
		}
		tab.snapshot.Items[0].Role = "tool"
		if got, _ := m.historyDisplayItems(tab); got[0].Text != "来源 · test" {
			t.Fatalf("trusted tool details: %s", got[0].Text)
		}
	}
}
