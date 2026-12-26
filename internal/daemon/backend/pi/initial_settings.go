package pi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// InitialLeaf comes from the same identity-checked, non-overtaken
// get_entries response as creation. A disk read still has to verify this leaf.
func (b *binding) InitialLeaf() string { return b.initialLeaf }

// A new routed writer stays private until a complete, current snapshot
// confirms its settings. Only the read may be retried, never the setters.
func (b *binding) applyInitialSettings(ctx context.Context, events *runEvents, staged []stagedEvent, model driver.Model, thinking string) ([]stagedEvent, error) {
	if model.Provider == "" || model.ID == "" {
		return nil, driver.ErrUnavailable
	}
	_, staged, err := startupRead(ctx, b.c, events, staged, nil, func(ctx context.Context) (json.RawMessage, error) {
		if _, err := rpcSetModel(model.Provider, model.ID).Write(ctx, b.c); err != nil {
			return nil, err
		}
		if thinking != "" {
			return rpcSetThinking(thinking).Write(ctx, b.c)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}

	// Match confirmSettings: the window bounds retries, not the first read.
	deadline := time.Now().Add(2 * time.Second)
	metadataOnly := false
	for remaining := 3; ; remaining-- {
		var rawState, rawEntries, rawStats json.RawMessage
		var overtaken, hasEntries bool
		_, staged, err = startupRead(ctx, b.c, events, staged, &overtaken, func(ctx context.Context) (json.RawMessage, error) {
			var err error
			if rawState, err = rpcState(ctx, b.c); err != nil {
				return nil, err
			}
			if _, ok := decodeStateIdentity(rawState, b.guard.path, b.guard.id, b.cwd); !ok {
				return nil, driver.ErrHistory
			}
			if !metadataOnly {
				rawEntries, err = rpcEntries(ctx, b.c)
				switch {
				case errors.Is(err, rpc.ErrFrameTooLarge):
					rawEntries = nil
				case err != nil:
					return nil, err
				case len(rawEntries) == 0:
					return nil, errors.New("missing Pi get_entries data")
				default:
					hasEntries = true
				}
			}
			if rawStats, err = rpcStats(ctx, b.c); err != nil {
				return nil, err
			}
			if len(rawStats) == 0 || string(rawStats) == "null" {
				return nil, errors.New("missing Pi get_session_stats data")
			}
			return nil, nil
		})
		if err != nil {
			return nil, err
		}
		var st struct {
			runState
			SessionName  string
			IsCompacting bool
		}
		if json.Unmarshal(rawState, &st) != nil {
			return nil, driver.ErrUnavailable
		}
		var leaf string
		if len(rawEntries) > 0 {
			if leaf, err = session.ExplicitLeaf(rawEntries, b.guard.id); err != nil {
				return nil, err
			}
		}
		stats, statsErr := session.DecodeStats(rawStats, st.Model.value.ContextWindow)
		if statsErr != nil {
			return nil, statsErr
		}
		if err := b.guard.disk(); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, err
		}
		provider, id, thinkingPtr := st.Model.value.Provider.value, st.Model.value.ID.value, st.ThinkingLevel.value
		if id == "" || thinkingPtr == nil {
			return nil, driver.ErrUnavailable
		}
		level := *thinkingPtr
		if overtaken && remaining > 1 && time.Now().Before(deadline) {
			metadataOnly = !hasEntries
			continue
		}
		if overtaken || provider != model.Provider || id != model.ID || thinking != "" && level != thinking {
			return nil, driver.ErrUnavailable
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.initialLeaf = leaf
		b.initial = settingsDisplay(st.Model.value.info(), &level)
		b.initial.Stats = &stats
		b.initial.Compacting = &st.IsCompacting
		events.initialName = st.SessionName
		return staged, nil
	}
}
