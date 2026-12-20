package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSessionSummaryBusyAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{ctx: t.Context()}
		s.plugins.manager = plugin.New("", nil)
		s.plugins.slots = make(chan struct{}, 1)
		h := &handle{s: s, id: "h", jobs: make(chan func())}
		s.handles = map[string]*handle{h.id: h}
		p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
		request := func(id uint64) {
			s.dispatch(p, proto.Frame{ID: id, Method: proto.MethodSessionSummary, Params: json.RawMessage(`{"session":"h","bindingEpoch":0}`)})
		}
		request(1) // stalled actor
		request(2)
		var busy, timeout proto.Frame
		require.NoError(t, json.Unmarshal((<-p.out).data, &busy))
		require.That(t, busy.ID == 2 && busy.Error != nil && busy.Error.Code == proto.CodeBusy, busy)
		start := time.Now()
		require.NoError(t, json.Unmarshal((<-p.out).data, &timeout))
		s.wg.Wait()
		require.That(t, timeout.ID == 1 && timeout.Error != nil && time.Since(start) == pluginReadBudget && len(s.plugins.slots) == 0, timeout)
	})
}

func TestSessionSummaryCoalescing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := &peer{ctx: ctx, out: make(chan outgoing, 8)}
		s := &Server{ctx: ctx, peers: map[*peer]bool{p: true}}
		s.plugins.summaryChanged = make(chan struct{}, 1)
		s.wg.Go(s.watchPluginSummaries)
		s.plugins.wakeSummaries()
		synctest.Wait()
		for range 100 {
			s.plugins.wakeSummaries()
		}
		synctest.Wait()
		require.That(t, len(p.out) == 1)
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		require.That(t, len(p.out) == 2, "missing trailing invalidation or uncoalesced burst")
		cancel()
		s.wg.Wait()
	})
}

// Stop the actor between capture and publication. The plugin sees a real Pi
// projection with recorded tool declarations, never a live backend query.
func TestSessionSummaryPublication(t *testing.T) {
	for _, change := range []string{"stream", "resubscribe", "writer", "permission", "reload", "replaced", "closing"} {
		t.Run(change, func(t *testing.T) {
			h, _ := livePluginContextFixture(t)
			s := h.s
			p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
			h.snapshot.Items = append(h.snapshot.Items, view.Item{Role: "tool", ToolName: "inspect",
				Details: json.RawMessage(`{"rows":[{"id":1,"name":"PRIVATE","ref":{"token":"HIDDEN_REF"}}]}`)})
			h.routes.stableN = len(h.snapshot.Items)
			snap := h.subscribeTestPeer(p, proto.SessionRef{})
			epoch := h.routes.writer.Source().Epoch
			require.That(t, snap.Meta.BindingEpoch == epoch && h.sessionRead(p, epoch).stamp.recorded != nil)
			s.cfg.StateDir, s.cfg.Plugins = privateStateDir(t), []string{"demo"}
			dir := filepath.Join(s.cfg.StateDir, "plugins")
			require.NoError(t, os.Mkdir(dir, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "demo.lua"), []byte(`return {id="demo",description="Test",onLoad=function(m)
				m.tools.transcript{driver={"pi"},tool="inspect",each="details.rows",index=".id",ref=".ref",rpc="demo.transcript"}
				m.summary.register("inspect",{title="Inspect",source={driver={"pi"},tool="inspect",
					card={blocks={{kind="list",each="details.rows",row={spans={{path=".name"},{path=".ref.token"}}}}}}}})
				m.summary.register("stats",{title="Stats",render=function(c)
					assert(not c.session.recorded and not c.session.items and not c.session.file)
					return {{kind="text",text=c.session.phase..":"..c.session.groups.user.count}}
				end})
			end}`), 0600))
			s.initPlugins()
			defer s.plugins.manager.Close()
			defer s.wg.Wait()
			q := proto.SessionSummaryParams{Session: h.id, BindingEpoch: &epoch}
			s.dispatch(p, proto.Frame{ID: 1, Method: proto.MethodSessionSummary, Params: marshal(q)})
			next := func() func() {
				t.Helper()
				select {
				case job := <-h.jobs:
					return job
				case early := <-p.out:
					t.Fatalf("premature reply: %s", early.data)
					return nil
				}
			}
			capture := next()
			capture()
			publish := next()
			switch change {
			case "stream":
				h.snapshot.Revision++
				h.snapshot.Items = nil
			case "resubscribe":
				delete(h.subs, p)
				h.subscribeTestPeer(p, proto.SessionRef{})
			case "writer":
				replacePluginWriter(t, h)
			case "permission":
				// Revoke catalog membership without changing the displayed identity or writer.
				_, changed, err := s.index.Observe(t.Context(), h.source, driver.Metadata{Key: h.coldMember.Key, CWD: "/other"})
				require.NoError(t, err)
				require.That(t, changed && !h.pluginReadable(t.Context(), p, epoch))
			case "reload":
				require.NoError(t, s.plugins.manager.ReloadOne("demo"))
				s.pluginsUpdated()
			case "replaced":
				// The manager has retired the old source, but the daemon has
				// not yet announced the replacement via pluginsUpdated.
				require.NoError(t, s.plugins.manager.Reload(nil))
			case "closing":
				h.retired = true
			}
			publish()
			s.wg.Wait()
			require.That(t, len(p.out) == 1, len(p.out))
			data := (<-p.out).data
			require.That(t, !bytes.Contains(data, []byte("HIDDEN_REF")), "published transcript ref")
			var frame proto.Frame
			require.NoError(t, json.Unmarshal(data, &frame))
			if change == "stream" {
				var result proto.SessionSummaryResult
				require.NoError(t, json.Unmarshal(frame.Result, &result))
				require.That(t, result.Revision == snap.Revision && len(result.Cards) == 2 && result.Cards[1].Text == "live:1", result)
				require.That(t, result.Cards[0].ID == "demo.inspect" && bytes.Contains(data, []byte("PRIVATE")), result)
			} else {
				require.That(t, !bytes.Contains(data, []byte("PRIVATE")), "published stale private tool data")
				require.That(t, frame.Error != nil && frame.Result == nil, frame)
			}
		})
	}
}
