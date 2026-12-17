package toolview_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
)

func TestUsageCounterBounds(t *testing.T) {
	r := toolview.New(compile(t, "tools", `{"driver":["pi"],"tool":"audit","card":{"title":"Audit"},
		"usage":{"each":"details.rows","index":".id",
		"live":{"input":".input","output":".output","turns":".turns"},
		"final":{"when":{"path":".stats","exists":true},"usage":".stats"}}}`))
	rows := `{"rows":[
		{"id":0,"input":1000000000,"output":1000000000,"turns":1000000,"stats":{"turns":1000000,"cacheRead":1000000000}},
		{"id":1,"input":1000000001,"output":1e308,"turns":1000001,"stats":{"output":1000000001}},
		{"id":2,"input":-3,"output":1.25,"turns":1e309,"stats":{"turns":1000001}},
		{"id":3,"input":"7","output":1e309,"turns":0.5,"stats":{"cacheWrite":-1}}
	]}`
	live, final := r.Usage("pi", "audit", "call", json.RawMessage(rows))
	if len(live) != 4 || live[0].Input != 1e9 || live[0].Output != 1e9 || live[0].Turns != 1e6 || len(final) != 1 || final[0].ID != "call:0" {
		t.Fatalf("invalid counter boundaries: %+v %+v", live, final)
	}
	for _, v := range live[1:] {
		if v.Input != 0 || v.Output != 0 || v.Turns != 0 {
			t.Fatalf("invalid counter contributed to live totals: %+v", v)
		}
	}
}

func TestUsageProjectionBudget(t *testing.T) {
	// A single root object can be referenced from every row. Charge the
	// projection, not just the small source document or the distinct values.
	r := toolview.New(compile(t, "tools", `{"driver":["pi"],"tool":"audit","card":{"title":"Audit"},
		"usage":{"each":"details.rows","index":".",
		"live":{"input":"details.input","output":"details.output","turns":"details.turns"},
		"final":{"when":{"path":"details.stats","exists":true},"usage":"details.stats","model":"details.model"}}}`))
	for _, tc := range []struct {
		name, call, model, extra string
		rows                     int
		accept                   bool
	}{
		{"at limits", "c", strings.Repeat("m", 256), "", 128, true},
		{"too many records", "c", "", "", 129, false},
		{"long model", "c", strings.Repeat("m", 257), "", 1, false},
		{"repeated object", "c", "", strings.Repeat("x", 1024), 65, false},
		{"escaped native usage", "c", "", strings.Repeat("<", 100), 128, false},
		{"escaped model", "c", strings.Repeat("&", 100), "", 128, false},
		{"escaped ID", strings.Repeat(">", 50), "", "", 128, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := make([]int, tc.rows)
			for i := range rows {
				rows[i] = i
			}
			indices, err := json.Marshal(rows)
			if err != nil {
				t.Fatal(err)
			}
			raw := fmt.Sprintf(`{"rows":%s,"model":%q,"stats":{"turns":1,"extra":%q}}`, indices, tc.model, tc.extra)
			live, final := r.Usage("pi", "audit", tc.call, json.RawMessage(raw))
			if tc.accept {
				if len(live) != tc.rows || len(final) != tc.rows || final[0].Model != tc.model {
					t.Fatalf("valid projection lost: %d live, %d final", len(live), len(final))
				}
			} else if live != nil || final != nil {
				t.Fatalf("oversized projection leaked %d live and %d final records", len(live), len(final))
			}
		})
	}
}
