package daemon

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func tailStart(h *handle, turn string, items ...view.Item) driver.Event {
	w := h.routes.writer
	h.routes.unkeyedStarted = true
	h.displayUpdate(w, driver.Event{Kind: driver.TurnStarted, Source: w.Source(), State: &driver.StateUpdate{}})
	e := driver.Event{Kind: driver.MessageUpdated, Source: w.Source(), TurnID: turn, Live: &driver.LiveFrame{Items: items}}
	for _, item := range items {
		e.Live.MessageCount = max(e.Live.MessageCount, item.MessageIndex)
	}
	h.displayUpdate(w, e)
	return e
}

func tailAccept(h *handle) {
	h.routes.sending = nil
	h.trackAccepted(catalog.Operation{ID: "run"}, "")
	h.publish()
}

func tailEnd(h *handle, through string, outcome driver.TurnOutcome) {
	src := h.routes.writer.Source()
	h.finishDisplay(driver.Event{Kind: driver.TurnEnded, Source: src, Outcome: outcome})
	h.routes.unkeyedStarted = false
	if through != "" {
		h.finishDisplay(driver.Event{Kind: driver.HistoryStable, Source: src, TurnID: h.routes.stream.live.displayTurn, ItemID: through})
	}
}

func tailPair(i int) []view.Item {
	return []view.Item{
		{ID: "u", Role: "user", MessageIndex: 1, Text: fmt.Sprint("question", i)},
		{ID: "a", Role: "assistant", MessageIndex: 2, Text: fmt.Sprint("reply", i)},
	}
}

func TestRouteLiveTailStartGate(t *testing.T) {
	var early []view.Item
	for _, order := range []string{"early", "late", "reject"} {
		h := liveDisplayHandle(t)
		if order == "early" {
			tailAccept(h)
		}
		tailStart(h, "one", tailPair(1)...)
		tailStart(h, "retry", view.Item{ID: "a", Role: "assistant", MessageIndex: 1, Text: "success"})
		if order != "early" {
			require.That(t, len(h.snapshot.Items) == 0 && h.routes.live.frame == nil, h.snapshot)
		}
		if order == "reject" {
			h.routes.sending = nil
			h.routes.discardUnacceptedDisplay()
			h.routes.sending = &routeInput{}
			tailStart(h, "new", tailPair(2)...)
			tailAccept(h)
			require.That(t, len(h.snapshot.Items) == 2 && h.snapshot.Items[0].Text == "question2", h.snapshot.Items)
			continue
		}
		if order == "late" {
			tailAccept(h)
		}
		s := h.snapshot
		require.That(t, len(s.Items) == 3 && s.Meta.MessageCount == 3 && s.Items[0].Text == "question1" && s.Items[1].Text == "reply1" && s.Items[2].Text == "success" && s.Items[2].MessageIndex == 3 && s.Items[1].ID != s.Items[2].ID, s.Items)
		if order == "early" {
			early = s.Items
		} else {
			require.That(t, reflect.DeepEqual(early, s.Items), early, s.Items)
		}
		h.routes.sending = &routeInput{}
		h.routes.discardUnacceptedDisplay()
		tailStart(h, "again", view.Item{ID: "a", Role: "assistant", MessageIndex: 1, Text: "continued"})
		require.That(t, len(h.snapshot.Items) == 4 && h.snapshot.Items[3].Text == "continued", h.snapshot.Items)
	}
}

func TestRouteLiveTailWindow(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	tailStart(h, "1", tailPair(1)...)
	first := h.snapshot
	tailEnd(h, "", driver.TurnCompleted)
	var history []view.Item
	for i := 1; i <= 300; i++ {
		pair := tailPair(i)
		if i > 1 {
			tailStart(h, fmt.Sprint(i), pair...)
			tailEnd(h, "", driver.TurnCompleted)
		}
		for _, v := range pair {
			v.ID += fmt.Sprint(i)
			v.MessageIndex += 2 * (i - 1)
			history = append(history, v)
		}
	}
	s := h.snapshot
	n := len(s.Items)
	require.That(t, h.routes.stableN == 0 && n > 0 && n <= 2*liveTailParts && len(h.routes.live.parts) <= liveTailParts && len(h.routes.live.ids) == n, n, len(h.routes.live.ids), h.routes.stableN)
	require.That(t, s.Meta.MessageCount == 600 && s.Items[0].MessageIndex == 601-n && s.Items[n-1].MessageIndex == 600, s.Meta.MessageCount, s.Items[0])
	for _, end := range []int{20, 598, 600} {
		base := h.state.MessageCount
		span := slices.Clone(history[base:end])
		for i := range span {
			span[i].MessageIndex -= base
		}
		h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: fmt.Sprint(end)}, MessageCount: end - base, Items: span}, true)
		retained := min(n, 600-end)
		require.That(t, h.routes.stableN == end && len(h.snapshot.Items) == end+retained && h.snapshot.Meta.MessageCount == 600, end, h.routes.stableN, len(h.snapshot.Items), h.snapshot.Meta.MessageCount)
	}
	require.That(t, first.Items[0].Text == "question1" && first.Items[1].MessageIndex == 2 && s.Items[n-1].Text == "reply300" && s.Items[n-1].ID == h.snapshot.Items[599].ID, first.Items, s.Items[n-1])
}

func TestRouteLiveTailByteBudget(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	for i := range 12 {
		pair := tailPair(i)
		pair[1].Text = strings.Repeat("x", 1<<20)
		tailStart(h, fmt.Sprint(i), pair...)
		tailEnd(h, "", driver.TurnCompleted)
	}
	rows := h.snapshot.Items
	require.That(t, len(rows) > 0 && len(rows) <= 16 && rows[0].Role == "user" && rows[len(rows)-1].MessageIndex == 24 && h.routes.stableN == 0, len(rows))
}

func TestRouteLiveTailRequestTool(t *testing.T) {
	var l routeLive
	l.start(nil, 0, false)
	l.current().request = true
	first := tailPair(1)
	call := view.Item{ID: "call", Role: "tool", ToolID: "x", ToolName: "run", Arguments: []byte(`{"cmd":"sleep"}`), MessageIndex: 2, Running: true}
	first[1] = call
	l.setFrame(&driver.LiveFrame{Items: first, MessageCount: 2}, 0, nil)

	l.start(nil, 0, false)
	l.current().request = true
	second := tailPair(2)
	second[0].ID = "injected"
	second[1] = view.Item{ID: "update", Role: "tool", ToolID: "x", MessageIndex: 2, Running: true, Text: "progress"}
	other := call
	other.ID, other.ToolID = "other", "y" // Same arguments, independent call.
	frame := driver.LiveFrame{Items: append(second, other), MessageCount: 2}
	check := func(want view.Item) {
		t.Helper()
		l.setFrame(&frame, 0, nil)
		rows := l.frame.Items
		require.That(t, len(rows) == 4 && reflect.DeepEqual(rows[1], want) && rows[2].Text == second[0].Text && rows[3].ToolID == "y", rows)
		require.That(t, l.parts[0].rows == 2 && l.parts[0].bytes == liveItemBytes(rows[0])+liveItemBytes(want), l.parts[0])
	}
	call.Text = "progress"
	check(call)
	frame.Items[1].Running, frame.Items[1].HasResult, frame.Items[1].Text = false, true, "done"
	call.Running, call.HasResult, call.Text = false, true, "done"
	// A supplied name is data, even if it happens to match the UI fallback.
	frame.Items[1].ToolName, call.ToolName = "tool", "tool"
	check(call)
	frame.Items[1] = second[1] // A replayed declaration cannot undo the result.
	check(call)
	require.That(t, first[1].Running && first[1].Text == "" && frame.Items[1].ID == "update")
}

func TestRouteLiveTailLargePromptImage(t *testing.T) {
	image := view.Image{MimeType: "image/png", Data: strings.Repeat("a", liveTailBytes-(256<<10))}
	for _, prompt := range []string{"inspect this", ""} {
		var l routeLive
		l.start(nil, 0, false)
		rows := tailPair(1)
		rows[0].Text, rows[0].Images = prompt, []view.Image{image}
		frame := driver.LiveFrame{Items: rows, MessageCount: 2, PromptDigest: sha256.Sum256([]byte(prompt))}
		l.setFrame(&frame, 0, nil)
		require.That(t, len(l.frame.Items) == 2 && len(l.frame.Items[0].Images) == 1, "lost fitting image")

		rows[1].Text = strings.Repeat("x", 320<<10)
		l.setFrame(&frame, 0, nil)
		got := l.frame.Items
		require.That(t, len(got) == 2 && got[0].ID == rows[0].ID && got[0].MessageIndex == 1 && reflect.DeepEqual(got[1], rows[1]), "lost prompt or reply")
		require.That(t, len(got[0].Images) == 0 && got[0].Text != "" && (prompt == "" || got[0].Text == prompt), "missing prompt text")
		require.That(t, len(rows[0].Images) == 1 && rows[0].Text == prompt, "changed input frame")
		require.That(t, l.current().bytes == liveItemBytes(got[0])+liveItemBytes(got[1]) && l.current().bytes <= liveTailBytes)
		covered, _ := l.requestCoverage(rows[:1])
		require.That(t, covered == 1, "native prompt did not match")
		covered, _ = l.requestCoverage(rows[1:])
		require.That(t, covered == 2, "native reply did not match")
	}
}

func TestRouteLiveTailWholeMessage(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	rows := make([]view.Item, liveTailRows+1)
	for i := range rows {
		rows[i] = view.Item{ID: fmt.Sprint(i), Role: "assistant", MessageIndex: max(1, i)}
	}
	e := tailStart(h, "window", rows...)
	s := h.snapshot
	require.That(t, len(s.Items) == liveTailRows-1 && s.Items[0].MessageIndex == 2 && s.Meta.MessageCount == liveTailRows && len(h.routes.live.ids) == len(s.Items), len(s.Items))
	h.displayUpdate(h.routes.writer, e)
	require.That(t, h.snapshot.Revision == s.Revision && rows[0].MessageIndex == 1 && rows[0].ID == "0")
}
