package pi

import (
	"context"
	"slices"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (d *Driver) SpeedPreference() driver.SpeedPreference { return d.speeds }

// ModelSpeeds is shared by both live catalogs and the cold preview. The
// extension only controls this provider. A live writer must also have
// confirmed each advertised level.
func ModelSpeeds(provider string, w *SpeedWriter) map[string]string {
	if provider != "openai-codex" {
		return nil
	}
	var levels []string
	if w != nil {
		levels = w.Levels()
	}
	tiers := make(map[string]string)
	for _, level := range codexFastLevels {
		if w == nil || slices.Contains(levels, level) {
			tiers[level] = level
		}
	}
	return tiers
}

// A coalesced wakeup is enough: the owner always reads current state.
func (m *SpeedModes) Attach(caller *rpc.Client) (*SpeedWriter, <-chan struct{}) {
	wake := make(chan struct{}, 1)
	return m.Writer(caller, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}), wake
}

func (w *SpeedWriter) Sync(ctx context.Context) error {
	release, err := w.Acquire(ctx, "")
	if err == nil {
		release()
	}
	return err
}
