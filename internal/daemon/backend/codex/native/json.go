package native

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// DecodeUnique rejects ambiguous native evidence before decoding identity,
// receipt or permission fields (including case-only duplicate keys).
func DecodeUnique(ctx context.Context, raw json.RawMessage, dst any) error {
	err := fsutil.DecodeUnique(ctx, raw, dst)
	if errors.Is(err, fsutil.ErrInvalidJSON) {
		return driver.ErrHistory
	}
	return err
}
