package session

import (
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestRunEvidenceHistoricUntimedUser(t *testing.T) {
	const history = `{"type":"session","id":"s"}
{"type":"message","id":"old","message":{"role":"user","content":"old"}}
{"type":"message","id":"end","parentId":"old","message":{"role":"assistant","stopReason":"stop","timestamp":9}}
{"type":"message","id":"new","parentId":"end","message":{"role":"user","content":"new","timestamp":10}}
{"type":"message","id":"reply","parentId":"new","message":{"role":"assistant","stopReason":"stop","timestamp":11}}`
	for _, tc := range []struct {
		name, from, to string
		want           []int64
	}{
		{"historic", "", "", []int64{10}},
		{"equal-time", `"timestamp":9`, `"timestamp":10`, nil},
		{"undated", `"timestamp":9`, `"timestamp":null`, nil},
		{"tool", `"stopReason":"stop"`, `"stopReason":"toolUse"`, nil},
		{"sibling-user", `"parentId":"old"`, `"parentId":null`, nil},
		{"sibling-terminal", `"parentId":"end"`, `"parentId":null`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := strings.NewReader(strings.Replace(history, tc.from, tc.to, 1))
			_, _, got, err := RunEvidence(r, 10, 1, func(i int, text string) bool { return i == 0 && text == "new" })
			require.NoError(t, err)
			require.Thatf(t, slices.Equal(got, tc.want), "got %v, want %v", got, tc.want)
		})
	}
}

func TestRunEvidenceUserSlots(t *testing.T) {
	const branch = `{"type":"session","id":"s"}
{"type":"message","id":"old","message":{"role":"assistant","stopReason":"stop","timestamp":1}}
{"type":"message","id":"a","parentId":"old","message":{"role":"user","content":"first","timestamp":10}}
{"type":"message","id":"tool","parentId":"a","message":{"role":"assistant","stopReason":"toolUse","timestamp":11}}
{"type":"message","id":"nested","parentId":"tool","parentToolCallId":"t","message":{"role":"user","timestamp":12}}
{"type":"message","id":"child","parentId":"nested","message":{"role":"assistant","parentToolCallId":"t","stopReason":"stop","timestamp":13}}
{"type":"message","id":"result","parentId":"child","message":{"role":"toolResult"}}
{"type":"message","id":"b","parentId":"result","timestamp":20,"message":{"role":"user","content":[{"type":"text","text":"second"}]}}
{"type":"message","id":"end","parentId":"b","message":{"role":"assistant","stopReason":"error","timestamp":20}}
{"type":"session_info","id":"meta","parentId":"end"}`
	for _, tc := range []struct {
		name, from, to string
		want           []int64
		unreadable     bool
	}{
		{"tools", "", "", []int64{10, 20}, false},
		{"abandoned-prefix", `"parentId":"result"`, `"parentId":"old"`, nil, false},
		{"abandoned-suffix", `"parentId":"b"`, `"parentId":"result"`, []int64{10}, false},
		{"prior-terminal", `"toolUse"`, `"aborted"`, nil, false},
		{"mismatch", `"first"`, `"different"`, nil, false},
		{"mixed", `"text":"second"}`, `"text":"second"},{"type":"image"}`, nil, false},
		{"missing-time", `"timestamp":10`, `"timestamp":null`, nil, false},
		{"broken-before-boundary", `"id":"old"`, `"id":"old","parentId":"missing"`, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := strings.NewReader(strings.Replace(branch, tc.from, tc.to, 1))
			stop, stamp, got, err := RunEvidence(r, 10, 2, func(i int, text string) bool {
				return text == []string{"first", "second"}[i]
			})
			require.That(t, (err != nil) == tc.unreadable && slices.Equal(got, tc.want), got, err)
			if len(tc.want) != 0 {
				require.That(t, stop == "error" && stamp == 20, stop, stamp)
			}
		})
	}
}
