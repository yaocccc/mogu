package daemon

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDraftAdoptionReprojectsSubscribers(t *testing.T) {
	reader := func(dialogs bool) *peer {
		p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
		p.logical.Store(true)
		p.routes.Store(dialogs)
		return p
	}
	next, observer, restricted := reader(true), reader(true), reader(false)
	h := handle{s: &Server{}, id: "draft", creation: &piCreation{creator: reader(true)},
		subs: map[*peer]*transcriptWindow{next: nil, observer: {budget: minHistoryBytes}, restricted: nil}}
	h.routes.dialogs = map[string]*routeDialog{"route": {}}
	h.snapshot = proto.Snapshot{Revision: 7, Meta: proto.SessionMeta{
		Intents: []string{"next"}, Dialogs: []proto.Dialog{{ID: "route"}, {ID: "other"}},
	}}
	before := h.snapshot
	before.Meta = h.subscriptionMeta(next)
	require.That(t, before.Meta.ReadOnly && len(before.Meta.Intents) == 0, before.Meta)

	// A verified reconnect can adopt without resubscribing. The existing
	// observer and the dialog-restricted peer must advance in lockstep.
	h.adoptDraft(next)
	require.That(t, len(next.out) == 1 && len(observer.out) == 1 && len(restricted.out) == 1, "missing adoption patch")
	require.NoError(t, before.Apply(receiveWindowPatch(t, next)))
	require.That(t, !before.Meta.ReadOnly && slices.Equal(before.Meta.Intents, []string{"next"}) && len(before.Meta.Dialogs) == 2, before.Meta)
	for _, p := range []*peer{observer, restricted} {
		patch := receiveWindowPatch(t, p)
		m := patch.Meta
		require.That(t, patch.Revision == before.Revision && m != nil && m.ReadOnly && len(m.Intents) == 0, patch)
		if p == restricted {
			require.That(t, len(m.Dialogs) == 1 && m.Dialogs[0].ID == "other", m.Dialogs)
		} else {
			require.That(t, len(m.Dialogs) == 2, m.Dialogs)
		}
	}
	require.That(t, !h.snapshot.Meta.ReadOnly && len(h.snapshot.Meta.Intents) == 1 && len(h.snapshot.Meta.Dialogs) == 2, h.snapshot.Meta)
}
