package daemon

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDraftAdoptionReprojectsSubscribers(t *testing.T) {
	t.Parallel()
	reader := func() *peer {
		return &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	}
	next, observer, previous := reader(), reader(), reader()
	h := handle{s: &Server{}, id: "draft", creation: &sessionCreation{creator: previous}}
	h.snapshot = proto.Snapshot{Revision: 7, Meta: proto.SessionMeta{
		Intents: []string{"next"}, Dialogs: []proto.Dialog{{ID: "route", BindingEpoch: 3}, {ID: "other"}},
	}}
	before := h.subscribeTestPeer(next, proto.SessionRef{})
	old := h.subscribeTestPeer(previous, proto.SessionRef{})
	h.subscribeTestPeer(observer, proto.SessionRef{MaxBytes: minHistoryBytes})
	require.That(t, before.Meta.ReadOnly && len(before.Meta.Intents) == 0, before.Meta)
	require.That(t, !old.Meta.ReadOnly && slices.Equal(old.Meta.Intents, []string{"next"}), old.Meta)

	// A verified reconnect can adopt without resubscribing. The previous
	// creator loses write access at the same revision the new one gains it.
	h.adoptDraft(next)
	require.That(t, len(next.out) == 1 && len(observer.out) == 1 && len(previous.out) == 1, "missing adoption patch")
	require.NoError(t, before.Apply(receiveWindowPatch(t, next)))
	require.That(t, !before.Meta.ReadOnly && slices.Equal(before.Meta.Intents, []string{"next"}) && len(before.Meta.Dialogs) == 2, before.Meta)
	for _, p := range []*peer{observer, previous} {
		patch := receiveWindowPatch(t, p)
		m := patch.Meta
		require.That(t, patch.Revision == before.Revision && m != nil && m.ReadOnly && len(m.Intents) == 0, patch)
		require.That(t, len(m.Dialogs) == 2 && m.Dialogs[0].ID == "route" && m.Dialogs[0].BindingEpoch == 3 && m.Dialogs[1].ID == "other", m.Dialogs)
	}
	require.That(t, !h.snapshot.Meta.ReadOnly && len(h.snapshot.Meta.Intents) == 1 && len(h.snapshot.Meta.Dialogs) == 2, h.snapshot.Meta)
}
