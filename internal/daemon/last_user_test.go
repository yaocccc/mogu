package daemon

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestLastUserListRejectsSearchAndIDs(t *testing.T) {
	f := newAdmissionFixture(t)
	for _, raw := range []string{
		`{"byLastUser":true,"query":"message"}`,
		`{"byLastUser":true,"source":"worker"}`,
		`{"byLastUser":true,"logicalIds":[]}`,
	} {
		var v proto.SessionsListParams
		require.NoError(t, json.Unmarshal([]byte(raw), &v))
		_, err := f.h.s.logicalList(t.Context(), v)
		var bad *proto.Error
		require.That(t, errors.As(err, &bad) && bad.Code == proto.CodeBadRequest, raw, err)
	}
}

func TestLastUserAcceptedDispatch(t *testing.T) {
	f := newAdmissionFixture(t)
	h := f.h
	h.s.handles[h.id] = h
	checkTime := func(row any, want int64) {
		t.Helper()
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(marshal(row), &fields))
		got, ok := fields["lastUserAt"]
		require.That(t, ok == (want != 0) && (!ok || string(got) == string(marshal(want))), row, want)
	}
	live := func(want int64) {
		t.Helper()
		h.s.mu.Lock()
		rows := h.s.liveForLocked(f.p2).Sessions
		h.s.mu.Unlock()
		require.That(t, len(rows) == 1, rows)
		checkTime(rows[0], want)
	}

	r := f.start(f.p1, f.input("root"))
	for h.routes.sending == nil || h.routes.sending.dispatch != dispatchAwaitReceipt {
		nextCodexPost(t, h)()
	}
	live(0)
	sent := f.operation("root").EvidenceAfter
	require.That(t, sent > 0, sent)
	// Keep receipt processing and work start in a later millisecond.
	time.Sleep(time.Until(time.UnixMilli(sent + 2)))
	root := f.finish(r, "accepted")
	live(sent)
	h.displayUpdate(h.routes.writer, driver.Event{Source: h.routes.writer.Source(), Kind: driver.MessageUpdated, TurnID: root.NativeReceipt,
		Live: &driver.LiveFrame{MessageCount: 1, Items: []view.Item{{ID: "answer", Role: "assistant", Text: "later"}}}})
	require.That(t, len(h.snapshot.Items) == 1 && h.snapshot.Items[0].Text == "later", h.snapshot.Items)
	live(sent)
	f.settle("root")
	live(sent)
	require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())

	// A newer native session without a confirmed send leads only the default list.
	ctx := t.Context()
	key := f.d.Seed("other", h.state.Cwd, "", nil)
	other, _, err := h.s.index.Observe(ctx, "worker", driver.Metadata{Key: key, CWD: h.state.Cwd})
	require.NoError(t, err)
	_, err = h.s.index.NoteActivity(ctx, key, time.Now().Add(time.Hour).UnixMilli())
	require.NoError(t, err)
	page, err := h.s.logicalList(ctx, proto.SessionsListParams{Cwd: h.state.Cwd})
	require.NoError(t, err)
	require.That(t, len(page.Sessions) == 2 && page.Sessions[0].LogicalID == other.ID, page)
	checkTime(page.Sessions[1], 0)
	page, err = h.s.logicalList(ctx, proto.SessionsListParams{ByLastUser: true, Indexed: true, ProjectCwd: h.state.Cwd})
	require.NoError(t, err)
	require.That(t, len(page.Sessions) == 2 && page.Sessions[0].LogicalID == h.logicalID, page)
	checkTime(page.Sessions[0], sent)
	checkTime(page.Sessions[1], 0)
}
