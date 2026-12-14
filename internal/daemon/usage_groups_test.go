package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type usageTestDriver struct {
	driver.Driver
	providers []string
	read      func(context.Context, string) ([]driver.PlanQuota, error)
}

func (d usageTestDriver) UsageProviders() []string { return d.providers }
func (d usageTestDriver) UsageFor(ctx context.Context, provider string) ([]driver.PlanQuota, error) {
	return d.read(ctx, provider)
}

func startUsageGroups(t *testing.T, m *plugin.Manager, saved []usageItem, instances ...driver.Instance) *Server {
	t.Helper()
	registry, err := driver.NewRegistry(instances...)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	s := &Server{ctx: ctx, backends: registry, plugins: pluginBridge{manager: m}}
	t.Cleanup(func() {
		cancel()
		s.wg.Wait()
		m.Close()
	})
	s.restoreUsageItems(saved)
	s.initUsage()
	return s
}

func TestUsageGroupCatalog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		codex := driver.PlanQuota{Provider: "openai-codex", Item: "codex", Label: "Codex"}
		claude := driver.PlanQuota{Provider: "anthropic", Item: "claude", Label: "Claude"}
		fable := driver.PlanQuota{Provider: "anthropic", Item: "fable", Label: " Fable\n"}
		release := make(chan struct{})
		round := 0
		pi := usageTestDriver{providers: []string{"openai-codex", "anthropic"}, read: func(ctx context.Context, provider string) ([]driver.PlanQuota, error) {
			if provider == "openai-codex" {
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return []driver.PlanQuota{codex}, nil
			}
			round++
			switch round {
			case 3:
				return nil, errors.New("temporary outage")
			case 4:
				return nil, nil
			case 5:
				return []driver.PlanQuota{fable}, nil
			}
			claude.ResetAt = int64(round)
			return []driver.PlanQuota{claude, fable}, nil
		}}
		native := usageTestDriver{providers: []string{"openai-codex"}, read: func(context.Context, string) ([]driver.PlanQuota, error) {
			return []driver.PlanQuota{codex}, nil
		}}
		s := startUsageGroups(t, plugin.New("", nil), nil,
			driver.Instance{ID: "pi", Kind: "pi", Driver: pi},
			driver.Instance{ID: "native", Kind: "codex", Driver: native})
		watch := &peer{ctx: s.ctx, out: make(chan outgoing, 16)}
		s.peers = map[*peer]bool{watch: true}
		want := []usageItem{
			{plugin.UsageSource{InstanceID: "pi", Provider: "openai-codex", Item: "codex"}, "Codex"},
			{plugin.UsageSource{InstanceID: "pi", Provider: "anthropic", Item: "claude"}, "Claude"},
			{plugin.UsageSource{InstanceID: "pi", Provider: "anthropic", Item: "fable"}, "Fable"},
			{plugin.UsageSource{InstanceID: "native", Provider: "openai-codex", Item: "codex"}, "Codex"},
		}
		check := func(items []usageItem, live, changes int) {
			t.Helper()
			synctest.Wait()
			if got := s.usageItems(); !slices.Equal(got, items) {
				t.Fatalf("catalog: %+v, want %+v", got, items)
			}
			s.usage.mu.Lock()
			got := len(s.usage.snapshot)
			s.usage.mu.Unlock()
			if got != live {
				t.Fatalf("live plans %d, want %d", got, live)
			}
			if got := len(watch.out); got != changes {
				t.Fatalf("catalog events %d, want %d", got, changes)
			}
			for range changes {
				var frame proto.Frame
				require.NoError(t, json.Unmarshal((<-watch.out).data, &frame))
				require.That(t, frame.Event == proto.EventPluginsChanged, frame)
			}
		}
		check(nil, 0, 0)
		time.Sleep(2 * time.Minute)
		check(nil, 0, 0) // reading settings is not a subscription
		s.usage.subscribe(&peer{ctx: s.ctx, out: make(chan outgoing, 16)}, 1)
		check(want[1:], 3, 2) // the blocked Pi request cannot stall its sibling
		close(release)
		check(want, 4, 1)
		s.usage.mu.Lock()
		rows := s.usage.snapshot
		s.usage.mu.Unlock()
		for i, row := range rows {
			require.That(t, row.InstanceID == want[i].InstanceID && row.Item == want[i].Item, row)
		}
		time.Sleep(time.Minute)
		check(want, 4, 0) // only the reset time changed
		time.Sleep(time.Minute)
		check(want, 2, 0) // a failed read clears values but keeps the catalog
		time.Sleep(time.Minute)
		check([]usageItem{want[0], want[3]}, 2, 1) // a successful empty report empties its group
		time.Sleep(time.Minute)
		check([]usageItem{want[0], want[2], want[3]}, 3, 1)
	})
}

func TestUsageGroupDemand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Chmod(dir, 0700))
		require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
		for _, id := range []string{"alpha", "beta"} {
			src := `return {id="` + id + `",setup=function(m) m.usage.subscribe() end}`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", id+".lua"), []byte(src), 0600))
		}
		m := plugin.New(dir, nil)
		require.NoError(t, m.Reload([]string{"alpha", "beta"}))
		cx := plugin.UsageSource{InstanceID: "pi", Provider: "openai-codex", Item: "codex"}
		cl := plugin.UsageSource{InstanceID: "pi", Provider: "anthropic", Item: "claude"}
		fb := plugin.UsageSource{InstanceID: "pi", Provider: "anthropic", Item: "fable"}
		all := []plugin.UsageSource{cx, cl, fb}
		disable := func(beta []plugin.UsageSource) {
			m.SetDisabledUsage(map[string][]plugin.UsageSource{"alpha": all, "beta": beta})
		}
		disable(all)
		var callsCX, callsCL, cancelled atomic.Int32
		pi := usageTestDriver{providers: []string{cx.Provider, cl.Provider}, read: func(ctx context.Context, provider string) ([]driver.PlanQuota, error) {
			if provider == cx.Provider {
				callsCX.Add(1)
				return []driver.PlanQuota{{Provider: provider, Item: cx.Item, Label: "Codex"}}, nil
			}
			switch callsCL.Add(1) {
			case 4:
				return []driver.PlanQuota{{Provider: provider, Item: cl.Item, Label: "Claude"}}, nil
			case 2:
				<-ctx.Done()
				cancelled.Add(1)
				return []driver.PlanQuota{{Provider: provider, Item: "stale", Label: "Stale"}}, nil
			}
			return []driver.PlanQuota{{Provider: provider, Item: cl.Item, Label: "Claude"}, {Provider: provider, Item: fb.Item, Label: "Fable"}}, nil
		}}
		// Restoration follows current registry order, not the old file's
		// order. Unknown groups and invalid keys cannot add settings rows.
		saved := []usageItem{
			{cl, "Claude"}, {fb, "Fable"}, {cx, " Codex\n"},
			{plugin.UsageSource{InstanceID: "removed", Provider: cx.Provider, Item: cx.Item}, "Old"},
			{plugin.UsageSource{InstanceID: "pi", Provider: cl.Provider, Item: "bad/key"}, "Bad"},
		}
		s := startUsageGroups(t, m, saved, driver.Instance{ID: "pi", Kind: "pi", Driver: pi})
		want := []usageItem{{cx, "Codex"}, {cl, "Claude"}, {fb, "Fable"}}
		check := func(a, b, c int32) {
			t.Helper()
			synctest.Wait()
			if x, y, z := callsCX.Load(), callsCL.Load(), cancelled.Load(); x != a || y != b || z != c {
				t.Fatalf("calls/cancellations %d/%d/%d, want %d/%d/%d", x, y, z, a, b, c)
			}
			require.That(t, slices.Equal(s.usageItems(), want), s.usageItems())
		}
		time.Sleep(2 * time.Minute)
		check(0, 0, 0) // even the initial poll is suppressed after restart
		disable([]plugin.UsageSource{cx, cl})
		s.refreshPluginSubscriptions()
		check(0, 1, 0) // only beta wants Fable; Claude shares the request
		time.Sleep(time.Minute)
		check(0, 2, 0)
		disable([]plugin.UsageSource{cl, fb})
		s.refreshPluginSubscriptions()
		check(1, 2, 1) // switching groups immediately cancels only Anthropic
		disable(all)
		s.refreshPluginSubscriptions()
		p := &peer{ctx: s.ctx, out: make(chan outgoing, 16)}
		s.usage.subscribe(p, 1)
		check(1, 2, 1) // a new consumer cannot bypass the rate limit
		time.Sleep(time.Minute)
		check(2, 3, 1) // the independent client wants both providers
		s.usage.leave(p)
		time.Sleep(2 * time.Minute)
		check(2, 3, 1)

		// Only Fable is enabled. When it disappears from a successful
		// report, demand must be recomputed without a settings change.
		disable([]plugin.UsageSource{cx, cl})
		s.refreshPluginSubscriptions()
		time.Sleep(2 * time.Minute)
		want = want[:2]
		check(2, 4, 1)
	})
}
