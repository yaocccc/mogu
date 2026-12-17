//go:build unix

package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPaginatedHistoryChecksFoldedSessionID(t *testing.T) {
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
	c, err := r.d.start(t.Context(), r.cwd, false)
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

func BenchmarkPaginatedHistory(b *testing.B) {
	for _, partial := range []bool{false, true} {
		b.Run(fmt.Sprintf("partial=%v", partial), func(b *testing.B) {
			r := setup(b)
			r.config(b, fmt.Sprintf(`{"historyMode":"paginated","partialTurns":%t,"pageSize":32}`, partial))
			w := r.open(b, nil)
			k := w.Source().Key
			require.NoError(b, w.Close())
			file := filepath.Join(r.home, "fixture-threads", k.ID+".json")
			raw, err := os.ReadFile(file)
			require.NoError(b, err)
			var thread map[string]any
			require.NoError(b, json.Unmarshal(raw, &thread))
			turns := make([]any, 4)
			body := strings.Repeat("history ", 256)
			for i := range turns {
				items := make([]any, 32)
				for j := range items {
					items[j] = map[string]any{"id": fmt.Sprint(j), "type": "agentMessage", "text": body}
				}
				turns[i] = map[string]any{"id": fmt.Sprint(i), "status": "completed", "items": items}
			}
			thread["turns"] = turns
			raw, err = json.Marshal(thread)
			require.NoError(b, err)
			require.NoError(b, os.WriteFile(file, raw, 0600))
			c, err := r.d.start(b.Context(), r.cwd, false)
			require.NoError(b, err)
			defer func() { require.NoError(b, c.Close()) }()
			b.ReportAllocs()
			for b.Loop() {
				s, err := r.d.load(b.Context(), c, k, r.cwd)
				require.That(b, err == nil && len(s.header.Turns) == len(turns) && s.projection.LastTurn() == "3", err)
			}
		})
	}
}
