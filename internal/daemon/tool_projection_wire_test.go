//go:build linux

package daemon_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestToolDisplaySubscriptionOverWire(t *testing.T) {
	const script = `return {id='demo',setup=function(m)
		m.tools.view({driver={'pi'}, tool='update_plan', card={title='Steps'}, detail={{kind='output'}}})
	end}`
	f := extensionFixture(t, "demo", []byte(script))
	legacy, full, lazy := f.connect(t), f.connect(t), f.connect(t)
	info := callResult[proto.DaemonInfo](full, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Contains(info.Features, proto.FeatureToolDisplay))
	i := legacy.create()
	legacy.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-plan"}, nil)
	legacy.until(i.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Plan ready"
	})
	legacy.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	sid := callResult[proto.SessionOpened](legacy, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}).Session.Session
	raw := legacy.snapshot(sid)
	index := slices.IndexFunc(raw.Items, func(item view.Item) bool { return item.ToolName == "update_plan" && item.HasResult })
	require.That(t, index >= 0 && raw.Items[index].Display == nil)
	complete := callResult[proto.Snapshot](full, proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, ToolDisplay: true})
	item := complete.Items[index]
	require.That(t, item.Display != nil && item.Display.Plugin == "demo" && len(item.Display.Detail) == 1)
	require.That(t, len(item.Details) > 0 && string(item.Details) == string(raw.Items[index].Details) && item.Text == raw.Items[index].Text)
	full.fails(proto.CodeBadRequest, proto.MethodSessionHistory, proto.SessionHistoryParams{Session: sid, Revision: complete.Revision, Before: index + 1})

	for _, enabled := range []bool{false, true} {
		s := callResult[proto.Snapshot](lazy, proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, MaxBytes: 65536, LazyToolDetails: true, ToolDisplay: enabled})
		page := callResult[proto.SessionHistoryPage](lazy, proto.MethodSessionHistory, proto.SessionHistoryParams{Session: sid, Revision: s.Revision, Before: index + 1})
		for _, v := range []view.Item{s.Items[index], page.Items[index-page.ItemBase]} {
			require.That(t, v.ToolSummary && len(v.Details) == 0 && (v.Display != nil) == enabled)
			if enabled {
				require.That(t, len(v.Display.Title) == 1 && len(v.Display.Detail) == 0)
			}
		}
		chunk := callResult[proto.SessionItemChunk](lazy, proto.MethodSessionItemChunk, proto.SessionItemChunkParams{Session: sid, Revision: s.Revision, Index: index})
		var v view.Item
		require.NoError(t, json.Unmarshal(chunk.Data, &v))
		require.That(t, chunk.Done && !v.ToolSummary && (v.Display != nil) == enabled && string(v.Details) == string(item.Details))
		if enabled {
			require.That(t, len(v.Display.Detail) == 1)
		}
	}

	// No backend subscriptions change here. The existing full reader must
	// receive removal and restoration without a native event or resubscribe.
	seen := 0
	for _, enabled := range []bool{false, true} {
		legacy.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "demo", Enabled: enabled}, nil)
		// Without the plugin, update_plan has no host display and falls back
		// to generic rendering of the retained record.
		done := func() bool {
			d := complete.Items[index].Display
			return enabled == (d != nil && d.Plugin == "demo") && (enabled || d == nil)
		}
		for !done() {
			if seen == len(full.events) {
				full.read()
				continue
			}
			e := full.events[seen]
			seen++
			if e.Event != proto.EventSessionPatch {
				continue
			}
			var p proto.Patch
			require.NoError(t, json.Unmarshal(e.Data, &p))
			if p.Session == sid && p.Revision > complete.Revision {
				require.NoError(t, complete.Apply(p))
			}
		}
		v := complete.Items[index]
		require.That(t, string(v.Details) == string(item.Details) && v.Text == item.Text && string(v.Arguments) == string(item.Arguments), "tool record changed", enabled)
		require.That(t, !enabled || len(v.Display.Detail) > 0, "missing detail after reload")
	}
	require.That(t, full.snapshot(sid).Items[index].Display == nil, "resubscribe retained prior opt-in")
}
