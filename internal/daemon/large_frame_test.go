package daemon

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// These unit cases inject a translated diagnostic to control history reads.
// TestPiOversizedFrameWire covers actual parsing, dispatch and warning text.
const frameWarning = "; skipped a frame, displayed history may be incomplete"

func frameLoss(h *handle, seq uint64, loss error) {
	w := h.routes.writer
	e := driver.Event{Source: w.Source(), Seq: seq, Kind: driver.TurnDiagnostic, Text: loss.Error(),
		State: &driver.StateUpdate{Panel: &driver.PanelUpdate{Kind: "notice", Level: "warning", Text: loss.Error() + frameWarning}}}
	h.observePiRouteHistory(e)
	h.displayUpdate(w, e)
}

func TestLargeFrameDisplayKeepsHistoryAndLiveEvents(t *testing.T) {
	h, p := pluginControllerFixture(t, "")
	w := h.routes.writer
	before := h.captureSnapshot()
	n := len(before.Items)
	require.That(t, n > 0 && before.Items[n-1].Text == "private user")
	for len(p.out) > 0 {
		receiveWindowPatch(t, p)
	}
	meta := driver.Event{Source: w.Source(), Kind: driver.StateUpdated, State: &driver.StateUpdate{Model: &session.ModelInfo{ID: "new"}}}
	h.displayUpdate(w, meta)
	h.displayUpdate(w, meta)
	require.That(t, len(p.out) == 1 && !h.snapshot.Meta.Busy && h.snapshot.Meta.Model.ID == "new" &&
		reflect.DeepEqual(h.snapshot.Items, before.Items),
		"expected one metadata patch, retained history, new model and no stale run")
	receiveWindowPatch(t, p)
	h.routes.unkeyedStarted = true
	tailAccept(h)
	rev := h.snapshot.Revision
	frameLoss(h, 2, rpc.ErrFrameTooLarge)
	frameLoss(h, 3, rpc.ErrInvalidFrame)
	require.That(t, h.piRoutePending == 3 && h.snapshot.Meta.Busy && h.snapshot.Revision == rev)
	// A clipped frame still counts omitted messages relative to the verified prefix.
	const ordinal = liveTailRows + 1
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.MessageUpdated, TurnID: "run",
		Live: &driver.LiveFrame{MessageCount: ordinal, Items: []session.Item{{ID: "answer", Role: "assistant", Text: "later", MessageIndex: ordinal}}}})
	h.displayUpdate(w, meta)
	require.That(t, h.piRoutePending == 3 && h.sessionRead(p, h.routes.epoch).stamp.partial, "metadata cleared the missing history")
	require.Thatf(t, h.snapshot.Revision == rev+1 && h.phase == proto.PhaseLive && len(h.snapshot.Items) == n+1 &&
		reflect.DeepEqual(h.snapshot.Items[:n], before.Items) && h.snapshot.Items[n].Text == "later" &&
		h.snapshot.Meta.MessageCount == before.Meta.MessageCount+ordinal && h.snapshot.Items[n].MessageIndex == h.snapshot.Meta.MessageCount,
		"lost live update: %+v", h.snapshot)
	want := []string{rpc.ErrFrameTooLarge.Error() + frameWarning, rpc.ErrInvalidFrame.Error() + frameWarning}
	warnings := 0
	for len(p.out) > 0 {
		var frame proto.Frame
		require.NoError(t, json.Unmarshal((<-p.out).data, &frame))
		if frame.Event == proto.EventSessionNotify {
			var n proto.Notify
			require.NoError(t, json.Unmarshal(frame.Data, &n))
			require.That(t, warnings < len(want) && n.Level == "warning" && n.Session == h.id && n.Message == want[warnings], n)
			warnings++
		}
	}
	require.Thatf(t, warnings == 2, "got %d notifications, want one per skipped frame", warnings)
	// A different native owner can neither replace the display nor fill its gap.
	other := meta
	other.Source.Key.ID = "different"
	other.State = &driver.StateUpdate{Model: &session.ModelInfo{ID: "wrong"}}
	h.displayUpdate(w, other)
	h.state.ID = other.Source.Key.ID
	require.That(t, h.snapshot.Meta.Model.ID == "new" && h.sessionRead(p, h.routes.epoch).snap.Revision == 0,
		"history reused across native session identities")
}

func TestLargeFrameSkippedEventRecovery(t *testing.T) {
	testSkippedEventRecovery(t, rpc.ErrFrameTooLarge)
}

func TestInvalidFrameSkippedEventRecovery(t *testing.T) {
	testSkippedEventRecovery(t, rpc.ErrInvalidFrame)
}

func testSkippedEventRecovery(t *testing.T, loss error) {
	t.Helper()
	h, p := pluginControllerFixture(t, "")
	instance, ok := h.s.backends.Lookup(h.source)
	require.That(t, ok)
	d := instance.Driver.(*contextRouteReader)
	r := &h.routes
	w := r.writer
	key := w.Source().Key
	before := h.sessionRead(p, r.epoch)
	require.That(t, before.snap.Revision != 0 && !before.stamp.partial && before.stamp.recorded != nil)
	d.suffix = `
{"type":"message","id":"a","parentId":"user","message":{"role":"assistant","content":"recovered"}}`
	r.unkeyedStarted = true
	tailAccept(h)
	overtaken := pendingPluginHistory(t, h, "a")
	frameLoss(h, 2, loss)
	require.That(t, h.piRoutePending == 2 && h.sessionRead(p, r.epoch).stamp.partial)
	overtaken()
	r.unkeyedStarted = false
	delete(r.turns, "")
	h.publish()
	require.That(t, !r.reading && r.tail == "user" && h.sessionRead(p, r.epoch).stamp.partial, "stale read or idle cleared the gap")

	h.stopLiveDisplay(true)
	require.NoError(t, w.Close())
	r.writer, h.phase = nil, proto.PhaseCold
	h.publish()
	require.That(t, h.sessionRead(p, r.epoch).stamp.partial, "cold read forgot the skipped frame")
	next, err := r.controller.Open(t.Context(), h.s.backends, h.source, driver.OpenRequest{
		Epoch: r.epoch + 1, CWD: h.state.Cwd, Resume: &key,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = next.Close() })
	r.writer, r.epoch, h.phase = next, next.Source().Epoch, proto.PhaseLive
	h.publish()
	require.That(t, h.sessionRead(p, r.epoch).stamp.partial, "replacement writer alone cleared the gap")
	pendingPluginHistory(t, h, "a")()
	read := h.sessionRead(p, r.epoch)
	n := len(before.snap.Items)
	require.That(t, read.snap.Revision > before.snap.Revision && !read.stamp.partial && read.stamp.recorded != nil &&
		h.piRoutePending == 0 && r.tail == "a" && len(read.snap.Items) == n+1 && read.snap.Items[n].Text == "recovered" &&
		reflect.DeepEqual(read.snap.Items[:n], before.snap.Items), "verified history did not restore the projection")
}

func testSessionCall(t testing.TB, f proto.Frame) sessionCall {
	t.Helper()
	c, err := parseSessionCall(f)
	require.NoError(t, err)
	return c
}

func TestSubmitCallSeparatesHandleAndDurableBody(t *testing.T) {
	frame := proto.Frame{Method: proto.MethodSessionSubmit, Params: json.RawMessage(`{"session":"h","operationId":"op","expectedSelectionVersion":0,"images":[{"mimeType":"image/png","data":"YQ=="}],"future":1}`)}
	c := testSessionCall(t, frame)
	v := c.submit
	require.That(t, c.ref.Session == "h" && c.Params == nil && v != nil && v.Session == "" && v.OperationID == "op" && v.ExpectedSelectionVersion != nil && len(v.Images) == 1 && v.Images[0].Data == "YQ==", "lost submit body or retained transient data")
	// Submit-specific errors wait until after the normal handle check.
	frame.Params = json.RawMessage(`{"session":"h","images":42}`)
	c = testSessionCall(t, frame)
	require.That(t, c.ref.Session == "h" && c.submit == nil, "malformed input accepted")
	frame.Params = json.RawMessage(`{"session":"h","bindingEpoch":"bad"}`)
	_, err := parseSessionCall(frame)
	require.That(t, err != nil, "malformed reference accepted")
}
