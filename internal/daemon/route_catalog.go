package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type routeDirectory struct {
	display      driver.ModelList
	rows         []proto.ModelRoute
	defaultRoute string
}

// A file preview describes history. Never replace its selection with a draft default.
func (d routeDirectory) applyPreview(out *proto.ModelsPreviewResult, file string) {
	out.Routes = d.rows
	out.DefaultRoute = ""
	if file == "" {
		out.DefaultRoute = d.defaultRoute
	}
}

// Called after instanceRoutes validated and mapped the models one-to-one.
func (s *Server) draftDefault(i driver.Instance, models []driver.RouteModel, rows []proto.ModelRoute) string {
	if i.ID != s.cfg.DefaultBackend || i.Health != driver.Ready {
		return ""
	}
	var id string
	for n, m := range models {
		if !m.Default {
			continue
		}
		if id != "" {
			return "" // ambiguous native default
		}
		id = rows[n].RouteID
	}
	return id
}

var (
	modelProbeBudget         = 2 * time.Second
	selectedModelProbeBudget = 5 * time.Second
)

// Probe in parallel, preserving registry order in the reply. Even an adapter
// that ignores cancellation cannot delay the picker past the directory budget.
func (s *Server) catalogFor(ctx context.Context, cwd, liveID string, live driver.LiveCatalog, only string) (routeDirectory, error) {
	dir, err, _ := s.catalogForTracked(ctx, cwd, liveID, live, only, nil)
	return dir, err
}

// catalogForTracked returns handedOff=true when ownership of calling doneProbe
// has been transferred to a spawned probe goroutine's defer (after releasing
// its scanner slot). Callers must invoke doneProbe if handedOff is false.
func (s *Server) catalogForTracked(ctx context.Context, cwd, liveID string, live driver.LiveCatalog, only string, doneProbe func()) (routeDirectory, error, bool) {
	if err := ctx.Err(); err != nil {
		return routeDirectory{}, err, false
	}
	instances := s.backends.Instances()
	type result struct {
		n int
		routeDirectory
		invalid error
	}
	ch := make(chan result, len(instances))
	budget := modelProbeBudget
	if only != "" {
		budget = selectedModelProbeBudget
	}
	probe, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	pending := 0
	handedOff := false
	for n, i := range instances {
		if i.Driver == nil || only != "" && only != i.ID {
			continue
		}
		if err := ctx.Err(); err != nil {
			return routeDirectory{}, err, handedOff
		}
		var release func()
		if s.scanner != nil {
			var ok bool
			release, ok = s.scanner.BeginModelProbe(i.ID)
			if !ok {
				if only != "" {
					return routeDirectory{}, logicalUnavailable("model_catalog_unavailable"), handedOff
				}
				continue
			}
		}
		var goroutineDone func()
		if doneProbe != nil && !handedOff {
			goroutineDone = doneProbe
			handedOff = true
		}
		pending++
		go func() {
			defer func() {
				if release != nil {
					release()
				}
				if goroutineDone != nil {
					goroutineDone()
				}
			}()
			if err := probe.Err(); err != nil {
				ch <- result{n: n, invalid: err}
				return
			}
			var models []driver.RouteModel
			var err error
			r := result{n: n}
			if live != nil && i.ID == liveID {
				models, err = live.LiveModels(probe, &r.display)
			} else if d, ok := i.Driver.(driver.RouteCatalog); ok {
				models, err = d.RouteModels(probe, cwd)
			} else {
				var base []driver.Model
				base, err = i.Driver.Models(probe, cwd)
				for _, m := range base {
					models = append(models, driver.RouteModel{Model: m})
				}
			}
			if err == nil && probe.Err() == nil {
				r.rows, r.invalid = instanceRoutes(i, models)
				if r.invalid == nil {
					r.defaultRoute = s.draftDefault(i, models, r.rows)
				}
			}
			// Partial results are useful to a picker. A failed single-instance
			// check, however, cannot establish that a selected model is absent.
			if only != "" {
				switch {
				case writerIdentityLost(err):
					r.invalid = errors.Join(logicalUnavailable("model_catalog_unavailable"), err)
				case errors.Is(err, context.DeadlineExceeded) || probe.Err() == context.DeadlineExceeded:
					r.invalid = logicalUnavailable("model_catalog_timeout")
				case errors.Is(err, driver.ErrClosed) || errors.Is(err, context.Canceled):
					r.invalid = errors.Join(logicalUnavailable("model_catalog_unavailable"), err)
				case err != nil || r.invalid != nil:
					r.invalid = logicalUnavailable("model_catalog_unavailable")
				}
			}
			ch <- r
		}()
	}
	parts := make([][]proto.ModelRoute, len(instances))
	var invalid error
	var dir routeDirectory
	collect := func(r result) {
		parts[r.n] = r.rows
		if instances[r.n].ID == liveID && r.invalid == nil && r.rows != nil {
			dir.display = r.display
		}
		if r.defaultRoute != "" {
			dir.defaultRoute = r.defaultRoute
		}
		if r.invalid != nil {
			invalid = r.invalid
		}
		pending--
	}
wait:
	for pending > 0 {
		select {
		case r := <-ch:
			collect(r)
		case <-probe.Done():
			// Keep healthy responses already delivered to the mailbox even if
			// the collector and its deadline are scheduled at the same time.
			for {
				select {
				case r := <-ch:
					collect(r)
				default:
					break wait
				}
			}
		}
	}
	if writerIdentityLost(invalid) {
		return routeDirectory{}, invalid, handedOff
	}
	if only != "" && probe.Err() == context.DeadlineExceeded && (pending > 0 || ctx.Err() != nil) {
		return routeDirectory{}, logicalUnavailable("model_catalog_timeout"), handedOff
	}
	if err := ctx.Err(); err != nil {
		return routeDirectory{}, err, handedOff
	}
	dir.rows = []proto.ModelRoute{}
	for n, part := range parts {
		if len(part) > 0 && s.scanner != nil {
			ids := make([]string, len(part))
			for k, r := range part {
				ids[k] = r.RouteID
			}
			s.scanner.RememberRoutes(instances[n].ID, ids)
		}
		dir.rows = append(dir.rows, part...)
	}
	if len(dir.rows) == 0 && invalid != nil {
		return routeDirectory{}, invalid, handedOff
	}
	return dir, nil, handedOff
}

// Namespace is part of both the public route hash and the creation intent.
func routeScope(d driver.Driver) string {
	switch scope := d.(type) {
	case discoveryScoper:
		return scope.DiscoveryNamespace()
	case interface{ RouteScope() string }:
		return scope.RouteScope()
	}
	return ""
}

func actualRoute(i driver.Instance, provider, model string) string {
	rows, e := instanceRoutes(i, []driver.RouteModel{{Model: driver.Model{Provider: provider, ID: model}}})
	if e != nil || len(rows) != 1 {
		return ""
	}
	return rows[0].RouteID
}

// A live binding may supply a narrower catalog than the cold preview. Always
// replace that instance's preview, never union it with failed live validation.
func instanceRoutes(i driver.Instance, models []driver.RouteModel) ([]proto.ModelRoute, error) {
	scope := routeScope(i.Driver)
	seen := map[string]bool{}
	rows := make([]proto.ModelRoute, 0, len(models))
	for _, m := range models {
		if m.ID == "" {
			return nil, fmt.Errorf("backend %s: empty model ID", i.ID)
		}
		hash := sha256.Sum256(marshal([5]string{i.Kind, i.ID, scope, m.Provider, m.ID}))
		id := "r1_" + base64.RawURLEncoding.EncodeToString(hash[:])
		if seen[id] {
			return nil, fmt.Errorf("backend %s: duplicate model route", i.ID)
		}
		seen[id] = true
		var levels []string
		if i.Capabilities.SetThinking {
			levels = slices.Clone(m.Thinking)
		}
		var speeds []string
		shared := m.SharedSpeed && preference(i) != nil
		for _, level := range []string{"normal", "fast", "ultrafast"} {
			if (!m.SharedSpeed || shared) && m.SpeedTiers[level] != "" {
				speeds = append(speeds, level)
			}
		}
		rows = append(rows, proto.ModelRoute{Speeds: speeds, SharedSpeed: shared && len(speeds) > 0, RouteID: id, BackendID: i.ID, BackendName: cmp.Or(i.Label, i.ID), Provider: m.Provider, Model: m.ID, Name: m.Name, Thinking: levels, Images: i.Capabilities.Images && m.Images, Available: i.Health == driver.Ready, Reason: i.HealthReason})
	}
	return rows, nil
}
