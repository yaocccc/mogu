package pi

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

// RecordingReader wraps a direct writer; the actor verifies its identity.
// There is intentionally no reader on the cold driver.
func RecordingReader(c *rpc.Client) driver.RecordingReader { return recording{c: c} }

type recording struct {
	c      *rpc.Client
	before func(context.Context) error
}

func (r recording) CallExtension(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return r.c.CallExtensionChecked(ctx, method, params, r.before)
}

func (r recording) ReadRecording(ctx context.Context, q driver.RecordingRequest) (driver.RecordingPage, error) {
	r.before = q.BeforeRead
	page, err := subsession.BridgePage(ctx, r, q)
	if err == nil {
		return page, nil
	}
	// Only local classifications may survive the adapter boundary.
	var remote *rpc.ExtensionError
	switch {
	case errors.Is(err, subsession.ErrInvalid):
		err = subsession.ErrInvalid
	case errors.Is(err, rpc.ErrExtensionUnavailable):
		err = rpc.ErrExtensionUnavailable
	case errors.As(err, &remote):
		switch remote.Code {
		case "transcript-not-found", "transcript-permission", "invalid-transcript":
			err = &rpc.ExtensionError{Code: remote.Code}
		default:
			err = driver.ErrUnavailable
		}
	default:
		err = safeBindingError(err)
	}
	return driver.RecordingPage{}, err
}

func (b *liveBinding) ReadRecording(ctx context.Context, q driver.RecordingRequest) (driver.RecordingPage, error) {
	if err := b.verifyAction(ctx); err != nil {
		return driver.RecordingPage{}, err
	}
	before := q.BeforeRead
	if before == nil {
		return driver.RecordingPage{}, driver.ErrUnavailable
	}
	q.BeforeRead = func(ctx context.Context) error {
		if err := b.verifyAction(ctx); err != nil {
			return err
		}
		return before(ctx)
	}
	page, err := (recording{c: b.c}).ReadRecording(ctx, q)
	if check := b.verifyAction(ctx); check != nil {
		return driver.RecordingPage{}, check
	}
	return page, err
}
