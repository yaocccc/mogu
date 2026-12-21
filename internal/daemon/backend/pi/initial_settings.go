package pi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// InitialLeaf comes from the same identity-checked, non-overtaken
// get_entries response as creation. A disk read still has to verify this leaf.
func (b *liveBinding) InitialLeaf() string { return b.initialLeaf }

// A new routed writer stays private until a complete, current snapshot
// confirms its settings. Only the read may be retried, never the setters.
func (b *liveBinding) applyInitialSettings(ctx context.Context, events *runEvents, staged []stagedEvent, model driver.Model, thinking string) ([]stagedEvent, error) {
	if model.Provider == "" || model.ID == "" {
		return nil, driver.ErrUnavailable
	}
	_, staged, err := startupRead(ctx, b.c, events, staged, nil, func(ctx context.Context) (json.RawMessage, error) {
		if _, err := pirpc.SetModel(model.Provider, model.ID).Write(ctx, b.c, nil); err != nil {
			return nil, err
		}
		if thinking != "" {
			return pirpc.SetThinking(thinking).Write(ctx, b.c, nil)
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
		var snapshot *session.PreparedSnapshot
		var overtaken bool
		_, staged, err = startupRead(ctx, b.c, events, staged, &overtaken, func(ctx context.Context) (json.RawMessage, error) {
			var err error
			snapshot, err = pirpc.QuerySnapshot(ctx, b.c, b.guard.path, b.guard.id, session.SnapshotPreparation{}, metadataOnly)
			return nil, err
		})
		var identity *pirpc.IdentityError
		if errors.As(err, &identity) {
			return nil, driver.ErrHistory
		}
		if err != nil {
			return nil, err
		}
		var state session.State
		state.ApplySnapshot(snapshot)
		if state.Cwd != "" && (!filepath.IsAbs(state.Cwd) || filepath.Clean(state.Cwd) != b.cwd) {
			return nil, driver.ErrHistory
		}
		if err := b.guard.disk(); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, err
		}
		provider, id, level, complete := snapshot.LiveSettings()
		if !complete {
			return nil, driver.ErrUnavailable
		}
		if overtaken && remaining > 1 && time.Now().Before(deadline) {
			metadataOnly = !snapshot.HasEntries()
			continue
		}
		if overtaken || provider != model.Provider || id != model.ID || thinking != "" && level != thinking {
			return nil, driver.ErrUnavailable
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.initialLeaf = state.ExplicitLeaf()
		b.initial = settingsDisplay(state.Model, &level)
		b.initial.Stats = new(state.Stats)
		b.initial.Compacting = new(state.Compacting)
		if state.Steering != nil || state.FollowUp != nil {
			b.initial.Queue = &driver.QueueSnapshot{Steering: state.Steering, FollowUp: state.FollowUp}
		}
		events.initialName = state.Name
		return staged, nil
	}
}
