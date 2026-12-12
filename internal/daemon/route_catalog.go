package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type routeDirectory struct {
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

// Validate the handoff destination using only its owned, identity-checked
// binding. Neither other instances nor cold hints authorize a live model.
func (s *Server) liveRouteCatalog(ctx context.Context, cwd, instanceID string, b driver.LiveCatalog) ([]proto.ModelRoute, error) {
	if b == nil {
		return nil, driver.ErrUnavailable
	}
	if _, ok := s.backends.Lookup(instanceID); !ok {
		return nil, driver.ErrUnknownInstance
	}
	d, err := s.catalogFor(ctx, cwd, instanceID, b, instanceID)
	return d.rows, err
}

const (
	modelProbeBudget         = 2 * time.Second
	selectedModelProbeBudget = 5 * time.Second
)

// Probe in parallel, preserving registry order in the reply. Even an adapter
// that ignores cancellation cannot delay the picker past the directory budget.
func (s *Server) catalogFor(ctx context.Context, cwd, liveID string, live driver.LiveCatalog, only string) (routeDirectory, error) {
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
	for n, i := range instances {
		if i.Driver == nil || only != "" && only != i.ID {
			continue
		}
		var release func()
		if s.scanner != nil {
			var ok bool
			release, ok = s.scanner.BeginModelProbe(i.ID)
			if !ok {
				if only != "" {
					return routeDirectory{}, logicalUnavailable("model_catalog_unavailable")
				}
				continue
			}
		}
		pending++
		go func() {
			if release != nil {
				defer release()
			}
			var models []driver.RouteModel
			var err error
			if live != nil && i.ID == liveID {
				models, err = live.LiveModels(probe)
			} else if d, ok := i.Driver.(driver.RouteCatalog); ok {
				models, err = d.RouteModels(probe, cwd)
			} else {
				var base []driver.Model
				base, err = i.Driver.Models(probe, cwd)
				for _, m := range base {
					models = append(models, driver.RouteModel{Model: m})
				}
			}
			r := result{n: n}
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
				case errors.Is(err, context.DeadlineExceeded) || probe.Err() == context.DeadlineExceeded:
					r.invalid = logicalUnavailable("model_catalog_timeout")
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
	if only != "" && probe.Err() == context.DeadlineExceeded && (pending > 0 || ctx.Err() != nil) {
		return routeDirectory{}, logicalUnavailable("model_catalog_timeout")
	}
	if err := ctx.Err(); err != nil {
		return routeDirectory{}, err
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
		return routeDirectory{}, invalid
	}
	return dir, nil
}

// Namespace is part of both the public route hash and the creation intent.
func routeScope(d driver.Driver) string {
	switch scope := d.(type) {
	case interface{ DiscoveryNamespace() string }:
		return scope.DiscoveryNamespace()
	case interface{ RouteScope() string }:
		return scope.RouteScope()
	}
	return ""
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
		raw, err := json.Marshal([5]string{i.Kind, i.ID, scope, m.Provider, m.ID})
		if err != nil {
			return nil, err
		}
		hash := sha256.Sum256(raw)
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
		for _, level := range []string{"normal", "fast", "ultrafast"} {
			if m.SpeedTiers[level] != "" {
				speeds = append(speeds, level)
			}
		}
		rows = append(rows, proto.ModelRoute{Speeds: speeds, RouteID: id, BackendID: i.ID, BackendName: cmp.Or(i.Label, i.ID), Provider: m.Provider, Model: m.ID, Name: m.Name, Thinking: levels, Images: i.Capabilities.Images && m.Images, Available: i.Health == driver.Ready, Reason: i.HealthReason})
	}
	return rows, nil
}
