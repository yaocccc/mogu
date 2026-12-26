package quota

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestWeeklyWindowSelectionAndDisplayOptOut(t *testing.T) {
	t.Parallel()
	now := time.Unix(1700000000, 0)
	weekly := func(used any) map[string]any {
		return map[string]any{"used_percent": used, "reset_at": 1800000000, "limit_window_seconds": 604800}
	}
	for _, slot := range []string{"primary_window", "secondary_window"} {
		for _, used := range []any{19.8, "19.8", -5, 105} {
			other := "primary_window"
			if slot == other {
				other = "secondary_window"
			}
			root := map[string]any{"usageDisplay": map[string]any{"show": true}, "rate_limit": map[string]any{slot: weekly(used), other: map[string]any{"limit_window_seconds": 18000, "used_percent": 99, "reset_at": 1800000000}}}
			data, _ := json.Marshal(root)
			s, err := decodeCodex(data, now)
			require.Thatf(t, err == nil && s.RemainingPercent != nil && s.ResetAt.Unix() == 1800000000, "weekly %s: %+v %v", slot, s, err)
			want := 80.2
			if used == -5 {
				want = 100
			}
			if used == 105 {
				want = 0
			}
			require.Thatf(t, *s.RemainingPercent == want, "remaining=%v want %v", *s.RemainingPercent, want)
		}
	}
	for _, raw := range []string{
		`{"rate_limit":{"primary_window":{"used_percent":10,"reset_at":1800000000,"limit_window_seconds":18000}}}`,
		`{"rate_limit":{"secondary_window":{"used_percent":10,"reset_at":1800000000}}}`,
		`{"rate_limit":{"secondary_window":{"used_percent":10,"reset_at":1800000000,"limit_window_seconds":604801}}}`,
		`{"rate_limit":{"secondary_window":{"used_percent":null,"reset_at":1800000000,"limit_window_seconds":604800}}}`,
		`{"rate_limit":{"secondary_window":{"used_percent":"NaN","reset_at":1800000000,"limit_window_seconds":604800}}}`,
		`{"rate_limit":{"secondary_window":{"used_percent":true,"reset_at":1800000000,"limit_window_seconds":604800}}}`,
		`{"rate_limit":{"secondary_window":{"used_percent":10,"reset_at":null,"limit_window_seconds":604800}}}`,
		`{"rate_limit":{"secondary_window":{"used_percent":10,"reset_at":1e300,"limit_window_seconds":604800}}}`,
		`{"rate_limit":{"secondary_window":{"used_percent":10,"reset_at":1800000000,"limit_window_seconds":604800,"usageDisplay":{"show":false}}}}`,
		`{"rate_limit":null,"credits":null}`,
		`{"usageDisplay":{"show":null},"rate_limit":{"secondary_window":{"used_percent":10,"reset_at":1800000000,"limit_window_seconds":604800}}}`,
		`{"usageDisplay":{"show":"true"},"rate_limit":{"secondary_window":{"used_percent":10,"reset_at":1800000000,"limit_window_seconds":604800}}}`,
		`{"usageDisplay":null,"rate_limit":{"secondary_window":{"used_percent":10,"reset_at":1800000000,"limit_window_seconds":604800}}}`,
	} {
		s, err := decodeCodex([]byte(raw), now)
		require.Thatf(t, err == nil && s.RemainingPercent == nil && s.ResetAt.IsZero(), "invalid/nonweekly quota was displayed: %+v %v", s, err)
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(goodCodexPayload), &payload)
	payload["usageDisplay"] = map[string]any{"show": false}
	data, _ := json.Marshal(payload)
	s, err := decodeCodex(data, now)
	require.That(t, err == nil && s.RemainingPercent == nil && s.Credits == nil, "global response opt-out ignored")
}

func TestCreditShapesAndUnknowns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw       string
		balance   *float64
		unlimited bool
	}{
		{`{"has_credits":true,"balance":82334}`, floatPtr(82334), false},
		{`{"has_credits":true,"balance":"82334.5"}`, floatPtr(82334.5), false},
		{`{"has_credits":false,"balance":"0"}`, floatPtr(0), false},
		{`{"has_credits":false}`, nil, false},
		{`{"has_credits":false,"balance":88}`, nil, false},
		{`{"has_credits":true}`, nil, false},
		{`{"balance":null}`, nil, false},
		{`{"balance":true}`, nil, false},
		{`{"balance":""}`, nil, false},
		{`{"balance":"Infinity"}`, nil, false},
		{`{"balance":-1}`, nil, false},
		{`{"unlimited":true,"balance":999}`, nil, true},
		{`{"unlimited":true}`, nil, true},
		{`{"balance":5,"usageDisplay":{"show":false}}`, nil, false},
	} {
		s, err := decodeCodex([]byte(`{"credits":`+tc.raw+`}`), time.Unix(1700000000, 0))
		require.NoError(t, err)
		require.Thatf(t, (s.Credits == nil) == (tc.balance == nil) && !(s.Credits != nil && *s.Credits != *tc.balance) && s.UnlimitedCredits == tc.unlimited, "credit %s => %+v", tc.raw, s)
	}
}

func floatPtr(v float64) *float64 { return &v }
