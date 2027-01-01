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
	display driver.ModelList
	rows    []proto.ModelRoute
}

const remotePreviewBudget = 6 * time.Second

var (
	modelProbeBudget         = 2 * time.Second
	selectedModelProbeBudget = 5 * time.Second
)

type catalogQuery struct {
	cwd, only string
	live      driver.LiveCatalog            // only for the selected instance, never another adapter
	current   driver.Model                  // display hint for the live probe, not permission to write
	draft     bool                          // cold previews alone allow extra time for remote catalogs
	match     func([]proto.ModelRoute) bool // exact cold lookup may stop at a validated match
}

// Probe in parallel, preserving registry order in the reply. A probe owns
// its scanner slot until it returns, even if the caller has stopped waiting.
func (s *Server) catalogFor(ctx context.Context, q catalogQuery) (routeDirectory, error) {
	if err := ctx.Err(); err != nil {
		return routeDirectory{}, err
	}
	instances := s.backends.Instances()
	type result struct {
		n int
		routeDirectory
		invalid error
	}
	ch := make(chan result, len(instances))
	budget := modelProbeBudget
	if q.only != "" {
		budget = selectedModelProbeBudget
	}
	probe, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var remote context.Context
	pending, remotePending := 0, 0
	for n, i := range instances {
		if i.Driver == nil || q.only != "" && q.only != i.ID {
			continue
		}
		if err := ctx.Err(); err != nil {
			return routeDirectory{}, err
		}
		var release func()
		if s.scanner != nil {
			var ok bool
			release, ok = s.scanner.BeginModelProbe(i.ID)
			if !ok {
				if q.only != "" {
					return routeDirectory{}, logicalUnavailable("model_catalog_unavailable")
				}
				continue
			}
		}
		// Only cold draft previews get extra time, never route validation.
		// Local probes keep their own deadline even in a mixed directory.
		probeCtx := probe
		if q.draft && i.Capabilities.RemoteModelCatalog {
			if remote == nil {
				var cancelRemote context.CancelFunc
				remote, cancelRemote = context.WithTimeout(ctx, remotePreviewBudget)
				defer cancelRemote()
			}
			probeCtx = remote
			remotePending++
		}
		pending++
		go func(probe context.Context) {
			if release != nil {
				defer release()
			}
			live := q.live != nil && q.only == i.ID
			if live && probe.Err() == nil {
				if d, ok := i.Driver.(driver.LiveCatalogContext); ok {
					probe = d.CatalogContext(probe, q.current)
				}
			}
			var models []driver.RouteModel
			r := result{n: n}
			err := probe.Err()
			switch {
			case err != nil:
				// An expired preparation needs the same verdict as a timed-out lookup.
				r.invalid = err
			case live:
				models, err = q.live.LiveModels(probe, &r.display)
			default:
				models, err = i.Driver.Models(probe, q.cwd)
			}
			if err == nil && probe.Err() == nil {
				r.rows, r.invalid = instanceRoutes(i, models)
			}
			// Partial results are useful to a picker. A failed single-instance
			// check, however, cannot establish that a selected model is absent.
			if q.only != "" {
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
		}(probeCtx)
	}
	parts := make([][]proto.ModelRoute, len(instances))
	var invalid error
	var dir routeDirectory
	collect := func(r result) {
		parts[r.n] = r.rows
		if q.live != nil && instances[r.n].ID == q.only && r.invalid == nil && r.rows != nil {
			dir.display = r.display
		}
		if r.invalid != nil {
			invalid = r.invalid
		}
		pending--
		if q.draft && instances[r.n].Capabilities.RemoteModelCatalog {
			remotePending--
		}
	}
wait:
	for pending > 0 {
		deadline := probe
		if remotePending > 0 {
			deadline = remote
		}
		select {
		case r := <-ch:
			collect(r)
			if q.match != nil && r.invalid == nil && q.match(r.rows) {
				// Each probe can still send once and release its own slot.
				break wait
			}
		case <-deadline.Done():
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
		return routeDirectory{}, invalid
	}
	if q.only != "" && probe.Err() == context.DeadlineExceeded && (pending > 0 || ctx.Err() != nil) {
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

func actualRoute(i driver.Instance, provider, model string) string {
	rows, e := instanceRoutes(i, []driver.RouteModel{{Model: driver.Model{Provider: provider, ID: model}}})
	if e != nil || len(rows) != 1 {
		return ""
	}
	return rows[0].RouteID
}

var routeSpeedLevels = []string{"normal", "fast", "ultrafast"}

// A live binding may supply a narrower catalog than the cold preview. Always
// replace that instance's preview, never union it with failed live validation.
func instanceRoutes(i driver.Instance, models []driver.RouteModel) ([]proto.ModelRoute, error) {
	if i.Driver == nil {
		return nil, fmt.Errorf("backend %s: missing driver", i.ID)
	}
	scope := i.Driver.Namespace()
	if scope == "" {
		return nil, fmt.Errorf("backend %s: empty namespace", i.ID)
	}
	seen := map[string]bool{}
	_, preview := i.Driver.(driver.CommandPreviewer)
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
		for _, level := range routeSpeedLevels {
			if m.SpeedTiers[level] != "" {
				speeds = append(speeds, level)
			}
		}
		rows = append(rows, proto.ModelRoute{Speeds: speeds, RouteID: id, BackendID: i.ID, BackendName: cmp.Or(i.Label, i.ID), Provider: m.Provider, Model: m.ID, Name: m.Name, Thinking: levels, Images: i.Capabilities.Images && m.Images, Available: i.Health == driver.Ready, CommandPreview: preview && i.Capabilities.Commands && i.Health == driver.Ready, Reason: i.HealthReason})
	}
	return rows, nil
}
