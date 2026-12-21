package pi

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/child"
	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
)

func (*Driver) NewRecordingReplay() driver.RecordingReplay { return &child.Replay{} }

type recording struct {
	c      *rpc.Client
	before func(context.Context) error
}

func (r recording) CallExtension(ctx context.Context, method string, params any) (json.RawMessage, error) {
	raw, err := r.c.CallExtensionChecked(ctx, method, params, r.before)
	if err != nil {
		return nil, recordingError(err)
	}
	return raw, nil
}

// Only local classifications may survive the adapter boundary.
func recordingError(err error) error {
	var remote *rpc.ExtensionError
	switch {
	case errors.Is(err, subsession.ErrInvalid):
		return subsession.ErrInvalid
	case errors.Is(err, rpc.ErrExtensionUnavailable):
		return driver.ErrRecordingUnsupported
	case errors.As(err, &remote):
		switch remote.Code {
		case "transcript-not-found":
			return driver.ErrRecordingMissing
		case "transcript-permission":
			return driver.ErrRecordingDenied
		case "invalid-transcript":
			return subsession.ErrInvalid
		}
		return driver.ErrUnavailable
	default:
		return safeBindingError(err)
	}
}

func (r recording) ReadRecording(ctx context.Context, q driver.RecordingRequest) (driver.RecordingPage, error) {
	r.before = q.BeforeRead
	page, err := child.BridgePage(ctx, r, q)
	if errors.Is(err, subsession.ErrInvalid) {
		return driver.RecordingPage{}, subsession.ErrInvalid
	}
	return page, err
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
