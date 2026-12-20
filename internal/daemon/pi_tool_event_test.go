package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiToolEventSharedDecodeMatchesRawConsumers(t *testing.T) {
	var got, want session.State
	views := workerUsageServer(t).plugins.toolViews()
	live := session.WorkingState{Active: true, Extensions: newToolUsage(views)}
	replay := session.WorkingState{Active: true, Extensions: newToolUsage(views)}
	now := time.Unix(42, 0)
	apply := func(batch ...string) {
		t.Helper()
		var records []session.ActorRecord
		var raw []json.RawMessage
		for _, data := range batch {
			e, record, ok := pirpc.DecodeActorEvent([]byte(data))
			ref, valid := pirpc.DecodeEvent([]byte(data))
			require.Thatf(t, valid == ok && reflect.DeepEqual(e, ref), "classification differs for %s: %+v vs %+v", data, e, ref)
			if ok {
				records = append(records, record)
				raw = append(raw, []byte(data))
			}
		}
		a, _ := got.ApplyActorRecords(records, &live, now, nil)
		b, _ := want.ApplyActorBatch(raw, &replay, now, nil)
		require.Thatf(t, a == b && reflect.DeepEqual(got, want) && reflect.DeepEqual(live, replay), "shared decode diverged after %v: items %+v vs %+v; usage %v vs %v", batch, got.Items, want.Items, live.Extensions, replay.Extensions)
	}
	const update = `{"type":"tool_execution_update","toolName":"worker","toolCallId":"x",`
	const usage = `{"toolCallId":"inner","details":{"kind":"worker-ui","tasks":[{"index":1,"usage":{"lastInput":42,"output":9}}]}}`
	first := update + `"partialResult":` + usage + `}`
	e, record, ok := pirpc.DecodeActorEvent([]byte(first))
	require.That(t, ok && record.Decoded != nil && e.ToolReport != nil && len(e.ToolReport.Details) > 0)
	require.That(t, e.ToolReport.ToolName == "worker" && e.ToolReport.ToolID == "x")
	require.That(t, &e.ToolReport.Details[0] == &record.Decoded.ToolDetails()[0], "report copied details")
	apply(first, update+`"partialResult":{"content":"tick","details":null}}`)
	require.That(t, live.View().Input == 42 && live.View().Output == 9, "lost intermediate usage")
	apply(update+`"partialResult":null}`, update+`"partialResult":{"content":null}}`)
	require.That(t, got.Items[0].Text == "" && string(got.Items[0].Details) == "null")
	// A malformed field for one consumer must not suppress the others.
	apply(
		update+`"isError":4,"partialResult":`+usage+`}`,
		update+`"partialResult":{"content":"ignored","isError":1,"details":{}}}`,
		update+`"partialResult":{"content":"kept","toolCallId":4}}`,
	)
	require.That(t, got.Items[0].Text == "kept")
	rng := rand.New(rand.NewPCG(13, 41))
	fields := []string{
		`"partialResult":{}`, `"partialResult":null`, `"partialResult":{"content":[{"type":"image"}]}`,
		`"partialResult":{"details":null}`, `"partialResult":{"content":[],"isError":true}`, `"args":null,"isError":false`,
		`"partialResult":` + usage, `"parentToolCallId":"p","partialResult":` + usage,
		`"partialResult":3`, `"partialResult":{"content":"text"}`, `"partialResult":{"content":{"invalid":true}}`,
	}
	for range 80 {
		batch := make([]string, 1+rng.IntN(5))
		for i := range batch {
			batch[i] = update + fields[rng.IntN(len(fields))] + `}`
		}
		apply(batch...)
	}
	apply(`{"type":"tool_execution_end","toolCallId":"x","toolName":"worker","partialResult":{},"result":{"content":"done","isError":false}}`, update+`"partialResult":{"content":"late"}}`)
	require.That(t, !got.Items[0].Running && got.Items[0].Text == "done")
	apply(`{"type":"message_end","message":{"role":"toolResult","toolName":"worker","toolCallId":"inner","details":{"kind":"worker-ui","tasks":[{"index":1,"usage":{"lastInput":7,"output":10}}]}}}`)
	require.That(t, live.View().Input == 7 && live.View().Output == 10, "inner call ID did not replace previous usage")
}

func TestPiToolTailPublishesChangesAndPreservesSnapshots(t *testing.T) {
	h := projectionHandle(t, &Server{})
	h.installRouteHistory(session.ProjectedSpan{MessageCount: 1, Items: []session.Item{
		{ID: "question", Role: "user", Text: "question", MessageIndex: 1},
	}})
	h.routes.unkeyedStarted = true
	tailAccept(h)
	w := h.routes.writer
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
	client := h.subscribeTestPeer(p, proto.SessionRef{})
	update := func(n int) {
		t.Helper()
		item := session.Item{ID: "tool:x", Role: "tool", ToolName: "read", ToolID: "x", MessageIndex: 1,
			Arguments: json.RawMessage(`{"path":"a"}`), Running: true, HasResult: true,
			Text: fmt.Sprintf("tick%d", n), Details: json.RawMessage(fmt.Sprintf(`{"n":%d}`, n))}
		h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.ToolUpdated, TurnID: "run", ItemID: item.ToolID,
			Display: &driver.DisplayUpdate{ToolName: item.ToolName}, Live: &driver.LiveFrame{MessageCount: 1, Items: []session.Item{item}}})
		require.That(t, len(p.out) == 1)
		require.NoError(t, client.Apply(receiveWindowPatch(t, p)))
		require.That(t, bytes.Equal(marshal(client), marshal(h.snapshot)), "patch does not reconstruct snapshot")
		require.That(t, h.itemSize(1) == len(marshal(client.Items[1])))
		require.That(t, client.Items[1].Text == item.Text && client.Items[1].Running && bytes.Equal(client.Items[1].Details, item.Details))
	}
	update(0)
	base := &h.snapshot.Items[0]
	update(1)
	require.That(t, &h.snapshot.Items[0] == base, "private history was recopied")
	held := h.captureSnapshot()
	before := marshal(held)
	h.publish()
	update(2)
	require.That(t, &h.snapshot.Items[0] != base, "shared history overwritten")
	update(3)
	require.That(t, bytes.Equal(before, marshal(held)), "retained snapshot changed")
}
