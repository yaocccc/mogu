package child

// Ported from pi-goui internal/extensions/worker/transcript.go.

import (
	"context"
	"encoding/json"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
)

type RPCClient interface {
	CallExtension(context.Context, string, any) (json.RawMessage, error)
}

// BridgePage uses only the host-selected method and descriptor. The supplied
// transport enforces BeforeRead at actual dispatch.
func BridgePage(ctx context.Context, client RPCClient, q driver.RecordingRequest) (driver.RecordingPage, error) {
	d := subsession.Transcript{ID: q.ID, Version: q.Version, Incomplete: q.Incomplete, Error: q.Error}
	if !d.Valid() || !toolview.ValidRecordingMethod(q.Method) || q.Cursor != "" && !subsession.ValidID(q.Cursor) || q.BeforeRead == nil {
		return driver.RecordingPage{}, subsession.ErrInvalid
	}
	if client == nil {
		return driver.RecordingPage{}, driver.ErrRecordingUnsupported
	}
	request := struct {
		Descriptor subsession.Transcript `json:"descriptor"`
		Cursor     string                `json:"cursor,omitempty"`
	}{d, q.Cursor}
	raw, err := client.CallExtension(ctx, q.Method, request)
	if err != nil {
		return driver.RecordingPage{}, err
	}
	var page driver.RecordingPage
	if json.Unmarshal(raw, &page) != nil || subsession.ValidatePage(page) != nil {
		return driver.RecordingPage{}, subsession.ErrInvalid
	}
	return page, nil
}
