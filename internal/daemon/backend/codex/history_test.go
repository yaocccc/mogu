//go:build unix

package codex

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPaginatedHistoryChecksFoldedSessionID(t *testing.T) {
	t.Parallel()
	r, b := openConfigured(t, `{"historyMode":"paginated"}`)
	key := b.Source().Key
	require.NoError(t, b.Close())
	for _, last := range []string{"first", "second"} {
		r.config(t, `{"headerSessions":["first","`+last+`"]}`)
		_, err := r.d.ReadHistory(t.Context(), key, driver.Span{})
		if last == "first" {
			require.NoError(t, err)
		} else {
			require.That(t, errors.Is(err, driver.ErrHistory), "accepted changed SessionID", err)
		}
	}
}

func TestPaginatedHistoryRejectsAmbiguousEvidence(t *testing.T) {
	t.Parallel()
	r, b := openConfigured(t, `{"historyMode":"paginated"}`)
	key := b.Source().Key
	require.NoError(t, b.Close())
	const summary = `{"data":[{"id":"t","status":"completed","itemsView":"summary","items":[]}],"nextCursor":null}`
	const full = `{"data":[{"id":"t","status":"completed","itemsView":"full","items":[]}],"nextCursor":null}`
	const empty = `{"data":[],"nextCursor":null}`
	const item = `{"data":[{"turnId":"t","item":{"id":"a","type":"agentMessage","text":"ok"}}],"nextCursor":null}`
	for _, tc := range []struct {
		name         string
		turns, items []string
	}{
		{"missingCursor", []string{`{"data":[]}`}, nil},
		{"emptyCursor", []string{`{"data":[],"nextCursor":""}`}, nil},
		{"duplicateData", []string{`{"data":[{}],"data":[],"nextCursor":null}`}, nil},
		{"duplicateCursor", []string{`{"data":[],"nextCursor":null,"NextCursor":null}`}, nil},
		{"foldedCursor", []string{`{"data":[],"nextCurſor":null,"nextCursor":null}`}, nil},
		{"partialTurn", []string{strings.Replace(summary, `"id":"t"`, `"id":"wrong","id":"t"`, 1)}, []string{item}},
		{"missingItemCursor", []string{summary}, []string{`{"data":[]}`}},
		{"duplicateItemData", []string{summary}, []string{`{"data":[{}],"Data":[],"nextCursor":null}`}},
		{"ambiguousItem", []string{summary}, []string{strings.Replace(item, `"turnId":"t"`, `"turnId":"other","turnId":"t"`, 1)}},
		{"repeatedCursor", []string{`{"data":[],"nextCursor":"cycle"}`}, nil},
		{"changedTurn", []string{full, strings.Replace(full, "completed", "failed", 1)}, nil},
		{"shorterPass", []string{full, empty}, nil},
		{"longerPass", []string{empty, full}, nil},
		{"changedItem", []string{summary}, []string{item, strings.Replace(item, "ok", "changed", 1)}},
		{"changedUnknown", []string{full, strings.Replace(full, `"status"`, `"other":1,"status"`, 1)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := json.Marshal(map[string]any{"historyReplies": map[string][]string{"thread/turns/list": tc.turns, "thread/items/list": tc.items}})
			require.NoError(t, err)
			r.config(t, string(config))
			h, err := r.d.ReadHistory(t.Context(), key, driver.Span{})
			require.Thatf(t, len(h.Records) == 0 && (errors.Is(err, rpc.ErrProtocol) || errors.Is(err, driver.ErrHistory)), "accepted incomplete history or wrong failure: %d records, %v", len(h.Records), err)
		})
	}
}

func TestPaginatedHistoryIgnoresPageBreaksAndWhitespace(t *testing.T) {
	t.Parallel()
	r, b := openConfigured(t, `{"historyMode":"paginated"}`)
	key := b.Source().Key
	require.NoError(t, b.Close())
	const row = `{"id":"one","status":"completed","itemsView":"full","items":[{"id":"a","type":"agentMessage","text":"a b"}]}`
	second := strings.Replace(row, "one", "two", 1)
	pages := []string{
		`{"data":[` + row + `],"nextCursor":"next"}`,
		`{"data":[` + second + `],"nextCursor":null}`,
		`{"data":[` + strings.ReplaceAll(row, ",", ", ") + "," + second + `],"nextCursor":null}`,
	}
	config, err := json.Marshal(map[string]any{"historyReplies": map[string][]string{"thread/turns/list": pages}})
	require.NoError(t, err)
	r.config(t, string(config))
	h, err := r.d.ReadHistory(t.Context(), key, driver.Span{})
	require.NoError(t, err)
	require.That(t, len(h.Records) == 2 && h.Records[0].Text == "a b" && h.Records[1].Text == "a b", "lost a turn")
}

func TestPaginatedHistoryChargesHydratedItemsOnce(t *testing.T) {
	t.Parallel()
	r, b := openConfigured(t, `{"historyMode":"paginated"}`)
	k := b.Source().Key
	require.NoError(t, b.Close())
	const summary = `{"data":[{"id":"t","status":"completed","itemsView":"summary","items":[]}],"nextCursor":null}`
	item := `{"id":"a","type":"agentMessage","text":"` + strings.Repeat("x", 3072) + `"}`
	config, err := json.Marshal(map[string]any{"historyReplies": map[string][]string{
		"thread/turns/list": {summary},
		"thread/items/list": {`{"data":[{"turnId":"t","item":` + item + `}],"nextCursor":null}`},
	}})
	require.NoError(t, err)
	r.config(t, string(config))
	c, err := r.d.start(t.Context(), r.cwd)
	require.NoError(t, err)
	defer func() { require.NoError(t, c.Close()) }()
	want := len(`{"id":"t","status":"completed","itemsView":"full","items":[]}`) + len(item)
	history := paginatedHistory{bytes: maxHistory - want}
	_, err = hydrate(t.Context(), c, k, &history)
	require.NoError(t, err)
	require.That(t, history.bytes == maxHistory && len(history.sizes) == 1 && int(history.sizes[0]) == want, "incorrect budget", history.bytes, history.sizes)
	history = paginatedHistory{bytes: maxHistory - want + 1}
	_, err = hydrate(t.Context(), c, k, &history)
	require.That(t, errors.Is(err, rpc.ErrLimit), "accepted an over-budget history", err)
}
