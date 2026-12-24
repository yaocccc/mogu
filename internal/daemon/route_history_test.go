package daemon

import (
	"context"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

type historyDraftStore struct{ driver.DraftStore }

func (historyDraftStore) InspectDraftLeaf(_ context.Context, key driver.NativeKey, cwd, leaf string) (driver.Metadata, bool, error) {
	return driver.Metadata{Key: key, CWD: cwd}, leaf == "reply", nil
}

const historyReply = `
{"id":"reply","parentId":"user","type":"message","message":{"role":"assistant","content":"answer"}}`

func TestRouteHistoryDraftPublication(t *testing.T) {
	h, creator := pluginControllerFixture(t, "")
	key := h.routes.writer.Source().Key
	// Use an empty index: this owner hasn't been published yet.
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	h.s.index, h.s.byLogical = idx, make(map[string]*handle)
	intent := catalog.Intent{OperationID: "create", Instance: h.source, Kind: key.Kind, Namespace: key.Namespace, CWD: h.state.Cwd}
	draft, err := idx.BeginCreate(t.Context(), intent)
	require.NoError(t, err)
	h.logicalID = draft.ID
	h.creation = &sessionCreation{op: intent.OperationID, instance: h.source, key: key, cwd: intent.CWD, creator: creator, store: historyDraftStore{}}
	d := pluginRouteDriver(t, h)
	d.Driver.(*drivertest.Fake).Seed(key.ID, intent.CWD, "reply", []driver.Record{{ID: "user"}, {ID: "reply", Parent: "user"}})
	d.suffix = historyReply
	before := d.reads
	h.readRouteThrough("earlier")
	h.readRouteThrough("reply")
	require.That(t, !h.routes.history.active() && h.routes.tail == "user", "read started before publication")
	h.probeDraft()
	nextCodexPost(t, h)()
	require.That(t, h.creation == nil && h.s.byLogical[draft.ID] == h && h.routes.history.active(), "publication did not resume history")
	nextCodexPost(t, h)()
	require.That(t, d.reads == before+1 && h.routes.tail == "reply" && h.routeContext.RecordedContext(key, "reply") != nil,
		"publication must read only the latest stable cursor")
}

func TestRouteHistoryTailDuringRead(t *testing.T) {
	h, _ := pluginControllerFixture(t, "")
	d := pluginRouteDriver(t, h)
	d.suffix = historyReply
	before := d.reads
	apply := pendingPluginHistory(t, h, "reply")
	d.suffix += `
{"id":"second","parentId":"reply","type":"message","message":{"role":"assistant","content":"later"}}`
	h.readRouteTail()
	h.readRouteTail()
	apply()
	require.That(t, h.routes.history.active(), "dropped the tail refresh queued during the first read")
	nextCodexPost(t, h)()
	require.That(t, d.reads == before+2 && h.routes.tail == "second" && !h.routes.history.active(), "expected one coalesced refresh to the latest leaf")
}

func TestRouteHistoryRecheck(t *testing.T) {
	h, _ := pluginControllerFixture(t, "")
	d := pluginRouteDriver(t, h)
	d.suffix = historyReply
	before := d.reads
	late := pendingPluginHistory(t, h, "reply")
	h.readRouteThrough("superseded")
	h.observeRouteHistory(driver.Event{Source: h.routes.writer.Source(), Kind: driver.TurnStarted, Seq: 9})
	require.That(t, h.routes.history.active(), "new evidence retired the outstanding read")
	h.readRouteThrough("reply")
	late()
	require.That(t, h.routes.tail == "user" && h.pendingHistorySeq == 9 && h.routes.history.active(), "stale result advanced or suppressed the recheck")
	nextCodexPost(t, h)()
	require.That(t, d.reads == before+2 && h.routes.tail == "reply" && h.pendingHistorySeq == 0, "same cursor not reverified")
}

func TestRouteHistoryDuringRelease(t *testing.T) {
	h, _ := pluginControllerFixture(t, "")
	pluginRouteDriver(t, h).suffix = historyReply
	late := pendingPluginHistory(t, h, "reply")
	_, ok := h.routes.beginRelease()
	require.That(t, ok)
	late()
	require.That(t, !h.routes.history.active() && h.routes.tail == "user" && h.routeContext.RecordedContext(h.nativeRef.Key, "reply") == nil,
		"release allowed late history to advance the display")
}
