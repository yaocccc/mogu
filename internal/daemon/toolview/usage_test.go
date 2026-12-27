package toolview_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
)

func TestUsageCounterBounds(t *testing.T) {
	r := toolview.New(usage(t, "tools", `{"driver":["pi"],"tool":"audit",
		"each":"details.rows","index":".id",
		"live":{"input":".input","output":".output","turns":".turns"}}`))
	rows := `{"rows":[
		{"id":0,"input":1000000000,"output":1000000000,"turns":1000000},
		{"id":1,"input":1000000001,"output":1e308,"turns":1000001},
		{"id":2,"input":-3,"output":1.25,"turns":1e309},
		{"id":3,"input":"7","output":1e309,"turns":0.5}
	]}`
	live := r.Usage("pi", "audit", "call", json.RawMessage(rows))
	if len(live) != 4 || live[0].Input != 1e9 || live[0].Output != 1e9 || live[0].Turns != 1e6 || live[0].ID != "call:0" {
		t.Fatalf("invalid counter boundaries: %+v", live)
	}
	for _, v := range live[1:] {
		if v.Input != 0 || v.Output != 0 || v.Turns != 0 {
			t.Fatalf("invalid counter contributed to live totals: %+v", v)
		}
	}
}

func TestUsageProjectionBudget(t *testing.T) {
	r := toolview.New(usage(t, "tools", `{"driver":["pi"],"tool":"audit",
		"each":"details.rows","index":".",
		"live":{"input":"details.input","output":"details.output","turns":"details.turns"}}`))
	for _, tc := range []struct {
		name, call string
		rows       int
		accept     bool
	}{
		{"at row limit", "c", 256, true},
		{"below encoded limit", strings.Repeat("x", 211), 256, true},
		{"above encoded limit", strings.Repeat("x", 212), 256, false},
		{"too many records", "c", 257, false},
		{"at ID limit", strings.Repeat("x", 4096), 1, true},
		{"long ID", strings.Repeat("x", 4097), 1, false},
		{"unsafe ID", "c\x1b", 1, false},
		{"repeated ID", strings.Repeat("x", 4096), 16, false},
		{"escaped ID", strings.Repeat(">", 50), 256, false},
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
			raw := fmt.Sprintf(`{"rows":%s}`, indices)
			live := r.Usage("pi", "audit", tc.call, json.RawMessage(raw))
			if tc.accept {
				if len(live) != tc.rows {
					t.Fatalf("valid projection lost: %d live", len(live))
				}
			} else if live != nil {
				t.Fatalf("oversized or invalid projection leaked %d live records", len(live))
			}
		})
	}
}
