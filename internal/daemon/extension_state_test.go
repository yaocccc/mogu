package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/view"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestExtensionStateRevisionsAndDetach(t *testing.T) {
	s := &Server{ctx: t.Context()}
	cfg := extensionConfig{
		{Driver: "pi", Key: "z", Renderer: "chart"},
		{Driver: "pi", Key: "a", Renderer: "checklist"},
	}
	s.plugins.backend.Store(&cfg)
	h := newHandle(s, "", "/fixture")
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 10)}
	h.subs[p] = nil
	h.syncExtensions()
	require.That(t, h.client == nil && h.extensions.config == nil, "cold subscription acquired backend state")

	// Seed two already requested streams. Their order is the order of the
	// declarations, not key order, map iteration order, or arrival order.
	h.client, h.phase = &rpc.Client{}, proto.PhaseLive
	h.extensions = handleExtensions{client: h.client, config: &cfg, byKey: make(map[string]*extensionStream)}
	var reads []context.Context
	for _, decl := range cfg {
		ctx, cancel := context.WithCancel(t.Context())
		reads = append(reads, ctx)
		h.extensions.byKey[decl.Key] = &extensionStream{decl: decl, cancel: cancel}
	}
	push := func(key string, rev uint64, data string) {
		h.acceptExtension(pirpc.ExtensionState{Key: key, Revision: rev, Data: json.RawMessage(data)})
		h.publish()
	}
	push("unknown", 1, `{}`)
	push("a", 1, `{}`)
	push("z", 3, `{"original":true}`)
	before := h.snapshot
	v := before.Meta.Extensions
	require.That(t, len(v) == 2 && v[0].Key == "z" && v[0].Renderer == "chart" && v[1].Key == "a", v)
	push("z", 3, `{"duplicate":true}`)
	push("z", 1, `{"stale":true}`)
	require.That(t, h.snapshot.Revision == before.Revision, "replayed data caused a patch")
	push("z", 4, `null`)
	push("z", 3, `{}`)
	require.That(t, len(h.snapshot.Meta.Extensions) == 1 && h.snapshot.Meta.Extensions[0].Key == "a", "stale data resurrected the view")
	push("z", 5, `{}`)
	require.That(t, h.snapshot.Meta.Extensions[0].Revision == 5 && string(v[0].Data) == `{"original":true}`, "old snapshot changed")

	// Removing one key must cancel only its own read and keep the other revision.
	reduced := cfg[1:]
	s.plugins.backend.Store(&reduced)
	h.publish()
	require.That(t, reads[0].Err() != nil && reads[1].Err() == nil && len(h.snapshot.Meta.Extensions) == 1)
	h.removeSubscriber(p)
	require.That(t, reads[1].Err() != nil && h.snapshot.Meta.Extensions == nil)
	push("a", 2, `{}`)
	require.That(t, h.snapshot.Meta.Extensions == nil, "accepted a push without a subscriber")
}

// A reader dropped inside emitPatch (here: history too large) is the same as
// an unsubscribe: only the last one takes the extension state with it, and
// that must not publish from within the publish that removed it.
func TestExtensionStateForcedDetach(t *testing.T) {
	s := &Server{ctx: t.Context()}
	cfg := extensionConfig{{Driver: "pi", Key: "a", Renderer: "todos"}}
	s.plugins.backend.Store(&cfg)
	h := newHandle(s, "", "/fixture")
	h.client, h.phase = &rpc.Client{}, proto.PhaseLive
	h.timelineMembers = []catalog.Member{{Instance: "fixture"}}
	full, windowed := &peer{ctx: t.Context(), out: make(chan outgoing, 4)}, &peer{ctx: t.Context(), out: make(chan outgoing, 4)}
	h.subs[full], h.subs[windowed] = nil, &transcriptWindow{budget: minHistoryBytes}
	read, cancel := context.WithCancel(t.Context())
	h.extensions = handleExtensions{client: h.client, epoch: h.routes.epoch, config: &cfg,
		byKey: map[string]*extensionStream{"a": {decl: cfg[0], cancel: cancel}}}
	h.acceptExtension(pirpc.ExtensionState{Key: "a", Revision: 1, Data: json.RawMessage(`{}`)})
	item := view.Item{ID: "block", Role: "assistant", Text: strings.Repeat("<", (8<<20)/6+1)}
	h.snapshot = proto.Snapshot{Revision: 2, Meta: proto.SessionMeta{Extensions: h.extensionViews()}, Items: []view.Item{item}}
	before := h.snapshot
	emit := func() {
		h.emitPatch(proto.Patch{Session: h.id, Revision: h.snapshot.Revision, Items: &proto.ItemsPatch{Items: h.snapshot.Items}})
	}

	emit()
	_, kept := h.subs[windowed]
	require.That(t, len(h.subs) == 1 && kept && read.Err() == nil && len(h.snapshot.Meta.Extensions) == 1 && h.snapshot.Revision == 2,
		"dropping one of two readers cleared the shared state")

	h.subs[windowed] = nil // now it cannot take the full timeline either
	emit()
	require.That(t, len(h.subs) == 0 && read.Err() != nil && h.extensions.config == nil, "last forced removal kept the stream")
	require.That(t, h.snapshot.Meta.Extensions == nil && h.snapshot.Revision == 3, h.snapshot.Revision)
	require.That(t, len(before.Meta.Extensions) == 1, "an earlier snapshot changed")
	for _, p := range []*peer{full, windowed} {
		var closed bool
		for len(p.out) > 0 {
			var f proto.Frame
			require.NoError(t, json.Unmarshal((<-p.out).data, &f))
			closed = closed || f.Event == proto.EventSessionClosed
		}
		require.That(t, closed, "reader was not told it was closed")
	}
}

func TestExtensionStateCoalescedReload(t *testing.T) {
	s := &Server{ctx: t.Context()}
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	const source = `return {id="demo",setup=function(m)
		m.backend.subscribe({driver="pi",key="demo",renderer="text"})
	end}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "demo.lua"), []byte(source), 0600))
	m := plugin.New(dir, nil)
	t.Cleanup(m.Close)
	s.plugins.manager = m
	h := newHandle(s, "", "/fixture")
	s.handles = map[string]*handle{h.id: h}
	reload := func(ids ...string) *extensionConfig {
		require.NoError(t, m.Reload(ids))
		s.refreshBackendSubscriptions()
		return s.plugins.backend.Load()
	}
	first := reload("demo")
	require.That(t, first != nil && len(*first) == 1 && reload("demo") == first, "unchanged declarations restarted streams")
	// A removed declaration must lose its identity even when its actor has
	// not processed the plugin-change notification yet.
	require.That(t, len(*reload()) == 0)
	next := reload("demo")
	require.That(t, len(h.extensionWake) == 1 && len(*next) == 1 && (*next)[0] != (*first)[0])
}
