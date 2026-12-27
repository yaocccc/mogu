package daemon

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

type lookupCatalog struct {
	*drivertest.Fake
	models func(context.Context) ([]driver.RouteModel, error)
}

func (d lookupCatalog) Models(ctx context.Context, _ string) ([]driver.RouteModel, error) {
	return d.models(ctx)
}

func lookupInstance(id string, models func(context.Context) ([]driver.RouteModel, error)) driver.Instance {
	return driver.Instance{ID: id, Kind: "fake", Health: driver.Ready,
		Driver: lookupCatalog{drivertest.New(drivertest.Config{Namespace: id}), models}}
}

func TestFindRouteAfterScannerRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		model := driver.RouteModel{Model: driver.Model{Provider: "p", ID: "same"}, Thinking: []string{"high"}}
		var slowCalls, canceled int
		slow := lookupInstance("remote", func(ctx context.Context) ([]driver.RouteModel, error) {
			slowCalls++
			select {
			case <-time.After(4 * time.Second):
				return []driver.RouteModel{model}, nil
			case <-ctx.Done():
				canceled++
				return nil, ctx.Err()
			}
		})
		slow.Capabilities.RemoteModelCatalog = true
		broken := lookupInstance("broken", func(context.Context) ([]driver.RouteModel, error) {
			return []driver.RouteModel{model, model}, nil
		})
		failed := lookupInstance("failed", func(context.Context) ([]driver.RouteModel, error) {
			return []driver.RouteModel{model}, driver.ErrHistory
		})
		owner := lookupInstance("owner", func(context.Context) ([]driver.RouteModel, error) {
			// Fake time advances only once the other probes have replied or blocked.
			time.Sleep(time.Second)
			return []driver.RouteModel{model}, nil
		})
		owner.Capabilities.SetThinking = true
		reg, err := driver.NewRegistry(slow, broken, failed, owner)
		require.NoError(t, err)
		s := &Server{backends: reg, scanner: catalog.NewScanner(reg, nil, nil)}
		start := time.Now()
		dir, err, _ := s.catalogForTracked(t.Context(), "", "", nil, "", true, nil)
		require.NoError(t, err)
		preview := time.Since(start)
		require.That(t, preview == 4*time.Second && len(dir.rows) == 2 && dir.rows[0].BackendID == "remote" && dir.rows[1].BackendID == "owner", preview, dir.rows)
		id := dir.rows[1].RouteID

		s.scanner = catalog.NewScanner(reg, nil, nil)
		start = time.Now()
		got, err := s.findRoute(t.Context(), "", id, "high")
		cold := time.Since(start)
		require.NoError(t, err)
		require.That(t, got.RouteID == id && got.BackendID == "owner" && s.scanner.RouteInstance(id) == "owner", got)
		synctest.Wait()
		require.That(t, canceled == 1, canceled)

		// The hint must narrow the next lookup, not authorize a stale capability.
		model.Thinking = nil
		start = time.Now()
		_, err = s.findRoute(t.Context(), "", id, "high")
		warm := time.Since(start)
		require.That(t, routeReason(err, "") == "unsupported_thinking" && slowCalls == 2, err, slowCalls)
		t.Logf("virtual elapsed: preview=%v cold=%v warm=%v", preview, cold, warm)
		require.That(t, cold == time.Second && warm == time.Second, cold, warm)
		got, err = s.findRoute(t.Context(), "", id, "")
		require.NoError(t, err)
		require.That(t, got.RouteID == id && len(got.Thinking) == 0 && slowCalls == 2, got, slowCalls)
	})
}

func TestFindRouteProbeLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var probe context.Context
		stuck := lookupInstance("stuck", func(ctx context.Context) ([]driver.RouteModel, error) {
			probe = ctx
			close(started)
			<-release // Ignore cancellation; the scanner slot must stay occupied.
			return nil, nil
		})
		owner := lookupInstance("owner", func(context.Context) ([]driver.RouteModel, error) {
			<-started
			return []driver.RouteModel{{Model: driver.Model{ID: "one"}}}, nil
		})
		reg, err := driver.NewRegistry(stuck, owner)
		require.NoError(t, err)
		s := &Server{backends: reg, scanner: catalog.NewScanner(reg, nil, nil)}
		// Leave one of the scanner's eight slots free on the stuck instance.
		for range 7 {
			done, ok := s.scanner.BeginModelProbe(stuck.ID)
			require.That(t, ok)
			defer done()
		}
		start := time.Now()
		_, err = s.findRoute(t.Context(), "", actualRoute(owner, "", "one"), "")
		_, free := s.scanner.BeginModelProbe(stuck.ID)
		close(release)
		synctest.Wait()
		require.NoError(t, err)
		require.That(t, time.Since(start) == 0 && probe.Err() == context.Canceled && !free, time.Since(start), probe.Err(), free)
		done, ok := s.scanner.BeginModelProbe(stuck.ID)
		require.That(t, ok, "probe leaked its scanner slot")
		done()
	})
}

func TestFindRouteMissAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		late := lookupInstance("late", func(ctx context.Context) ([]driver.RouteModel, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		bad := lookupInstance("bad", func(context.Context) ([]driver.RouteModel, error) {
			// A matching first row cannot authorize a duplicate catalog.
			m := driver.RouteModel{Model: driver.Model{ID: "one"}}
			return []driver.RouteModel{m, m}, nil
		})
		offline := lookupInstance("offline", func(context.Context) ([]driver.RouteModel, error) {
			return []driver.RouteModel{{Model: driver.Model{ID: "one"}}}, nil
		})
		offline.Health = driver.Unavailable
		reg, err := driver.NewRegistry(bad, offline, late)
		require.NoError(t, err)
		s := &Server{backends: reg, scanner: catalog.NewScanner(reg, nil, nil)}
		id := actualRoute(bad, "", "one")
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() {
			_, err := s.findRoute(ctx, "", actualRoute(offline, "", "one"), "")
			result <- err
		}()
		synctest.Wait()
		cancel()
		require.That(t, <-result == context.Canceled)
		start := time.Now()
		_, err = s.findRoute(t.Context(), "", id, "")
		require.That(t, routeReason(err, "") == "route_unavailable" && s.scanner.RouteInstance(id) == "" && time.Since(start) == modelProbeBudget, err, time.Since(start))
	})
}
