package pi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func actionWriteError(err error) error {
	if _, rejected := errors.AsType[*rpc.ResponseError](err); rejected {
		return driver.ErrUnavailable
	}
	return driver.ErrDeliveryUnknown
}

func (b *binding) actionOwner(ctx context.Context) error {
	if err := b.check(ctx); err != nil {
		return err
	}
	if current, _ := b.d.active.Load(b.src.Key); current != b {
		return driver.ErrClosed
	}
	if b.guard.drift.Load() {
		return driver.ErrHistory
	}
	return nil
}

// Identity verification itself waits for get_state. A reply from a retired
// writer cannot authorize a request or authenticate its result.
func (b *binding) verifyAction(ctx context.Context) error {
	if err := b.actionOwner(ctx); err != nil {
		return err
	}
	err := b.verify(ctx)
	if local := b.actionOwner(ctx); local != nil {
		return local
	}
	return safeBindingError(err)
}

// PreviewCommands loads the selected instance's project extensions, without
// reserving a native file, attaching a writer or granting session tools.
func (d *Driver) PreviewCommands(ctx context.Context, cwd string) ([]driver.Command, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := rpc.Start(rpc.Config{Bin: d.cfg.Bin, AgentDir: d.cfg.AgentDir, Args: d.cfg.Args, Cwd: cwd, NoSession: true})
	if err != nil {
		if c != nil {
			c.Close()
		}
		return nil, driver.ErrUnavailable
	}
	raw, err := startupRPC(ctx, c, 0, func(ctx context.Context) (json.RawMessage, error) {
		return rpcCommands().Write(ctx, c)
	}, func(event rpc.Event) error {
		// No session owns startup notices. Drain without retaining them,
		// but never answer an interactive extension on the user's behalf.
		var e struct{ Type string }
		if event.Err != nil || json.Unmarshal(event.Data, &e) != nil ||
			e.Type == "extension_ui_request" && rpcDecodeUI(event.Data, time.Now()).Dialog != nil {
			return driver.ErrUnavailable
		}
		return nil
	})
	if closeErr := c.Close(); err != nil || closeErr != nil {
		return nil, driver.ErrUnavailable
	}
	return decodeCommands(raw)
}

func (b *binding) Commands(ctx context.Context) ([]driver.Command, error) {
	if err := b.verifyAction(ctx); err != nil {
		return nil, err
	}
	raw, err := rpcCommands().Write(ctx, b.c)
	if check := b.verifyAction(ctx); check != nil {
		return nil, check
	}
	if err != nil {
		return nil, safeBindingError(err)
	}
	return decodeCommands(raw)
}

func decodeCommands(raw json.RawMessage) ([]driver.Command, error) {
	var catalog struct{ Commands []driver.Command }
	if json.Unmarshal(raw, &catalog) != nil || catalog.Commands == nil {
		return nil, driver.ErrUnavailable
	}
	for _, c := range catalog.Commands {
		if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Source) == "" {
			return nil, driver.ErrUnavailable
		}
	}
	return catalog.Commands, nil
}

func (b *binding) CompactWritten(ctx context.Context, instructions string, written chan<- struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// Share SendWritten's admission slot through the write, not through the
	// potentially long reply. The controller can then interrupt this operation.
	release, err := b.acquireWrite(ctx, written)
	if err != nil {
		return err
	}
	defer release()
	if err := b.verifyAction(ctx); err != nil {
		return err
	}
	_, _, err = rpcCompact(instructions).WriteNotified(ctx, b.c, release)
	if check := b.verifyAction(ctx); check != nil {
		return errors.Join(driver.ErrDeliveryUnknown, check)
	}
	if err != nil {
		return actionWriteError(err)
	}
	return nil
}
