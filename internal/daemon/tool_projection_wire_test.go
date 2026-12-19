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
	const script = `return {id='demo', description="Test", onLoad=function(m)
		m.tools.register{driver={'pi'}, tool='update_plan',
			card={title='Steps',blocks={{kind='button',key='plan',label='Details',on={click={view='plan'}}}}},
			views={plan={title='Plan',blocks={{kind='output'}}}}}
	end}`
	f := extensionFixture(t, "demo", []byte(script))
	plain, full, lazy := f.connect(t), f.connect(t), f.connect(t)
	i := plain.create()
	plain.turn(i, "/mogu-plan")
	plain.until(i.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Plan ready"
	})
	require.That(t, commands(t, f.root, "prompt") == 1, "tool views sent an extra prompt")
	started := starts(t, f.root)
	plain.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	sid := callResult[proto.SessionOpened](plain, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}).Session.Session
	raw := plain.snapshot(sid)
	index := slices.IndexFunc(raw.Items, func(item view.Item) bool { return item.ToolName == "update_plan" && item.HasResult })
	require.That(t, index >= 0 && raw.Items[index].Display == nil)
	complete := callResult[proto.Snapshot](full, proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, ToolDisplay: true})
	item := complete.Items[index]
	require.That(t, item.Display != nil && item.Display.Plugin == "demo" && item.Display.Detail == nil && item.Display.Blocks[0].Action != nil)
	req := proto.ToolViewParams{Session: sid, BindingEpoch: &complete.Meta.BindingEpoch, Item: item.ID, Target: item.Display.Blocks[0].Action.ID}
	report := callResult[proto.ToolViewResult](full, proto.MethodSessionToolView, req)
	require.That(t, report.Open.Title == "Plan" && report.Open.Blocks[0].Text == item.Text && report.Transcript == nil)
	plain.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
	require.That(t, len(item.Details) > 0 && string(item.Details) == string(raw.Items[index].Details) && item.Text == raw.Items[index].Text)
	// A zero budget still establishes a window, including tool projections on history reads.
	history := proto.SessionHistoryParams{Session: sid, Revision: complete.Revision, Before: index + 1}
	lazy.fails(proto.CodeBadRequest, proto.MethodSessionHistory, history)
	page := callResult[proto.SessionHistoryPage](full, proto.MethodSessionHistory, history)
	recorded := page.Items[index-page.ItemBase]
	require.That(t, recorded.ID == item.ID && string(recorded.Details) == string(item.Details) && recorded.Display.Blocks[0].Action.ID == req.Target)

	for _, enabled := range []bool{false, true} {
		s := callResult[proto.Snapshot](lazy, proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, MaxBytes: 65536, LazyToolDetails: true, ToolDisplay: enabled})
		page := callResult[proto.SessionHistoryPage](lazy, proto.MethodSessionHistory, proto.SessionHistoryParams{Session: sid, Revision: s.Revision, Before: index + 1})
		for _, v := range []view.Item{s.Items[index], page.Items[index-page.ItemBase]} {
			require.That(t, v.ToolSummary && len(v.Details) == 0 && (v.Display != nil) == enabled)
			if enabled {
				require.That(t, len(v.Display.Title) == 1 && v.Display.Detail == nil && v.Display.Blocks[0].Action.ID == req.Target)
			}
		}
		if enabled {
			got := callResult[proto.ToolViewResult](lazy, proto.MethodSessionToolView, req)
			require.That(t, got.Open.Blocks[0].Text == item.Text)
		} else {
			lazy.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
		}
		chunk := callResult[proto.SessionItemChunk](lazy, proto.MethodSessionItemChunk, proto.SessionItemChunkParams{Session: sid, Revision: s.Revision, Index: index})
		var v view.Item
		require.NoError(t, json.Unmarshal(chunk.Data, &v))
		require.That(t, chunk.Done && !v.ToolSummary && (v.Display != nil) == enabled && string(v.Details) == string(item.Details))
		if enabled {
			require.That(t, v.Display.Detail == nil && v.Display.Blocks[0].Action.ID == req.Target)
		}
	}

	// The existing full reader must receive removal and restoration
	// without a native event or resubscribe.
	seen := 0
	for _, enabled := range []bool{false, true} {
		plain.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "demo", Enabled: enabled}, nil)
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
		full.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
		if enabled {
			require.That(t, v.Display.Detail == nil && v.Display.Blocks[0].Action.ID != req.Target, "target not rotated")
			req.Target = v.Display.Blocks[0].Action.ID
			got := callResult[proto.ToolViewResult](full, proto.MethodSessionToolView, req)
			require.That(t, got.Open.Blocks[0].Text == item.Text)
		}
	}
	require.That(t, starts(t, f.root) == started && commands(t, f.root, "prompt") == 1, "cold tool view refresh started or prompted Pi")
	require.That(t, full.snapshot(sid).Items[index].Display == nil, "resubscribe retained prior opt-in")
	full.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
}
