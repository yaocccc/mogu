package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestReserveNativePathIsPerPiDraft(t *testing.T) {
	cwd := t.TempDir()
	d, err := pi.New(pi.Config{AgentDir: t.TempDir()})
	require.NoError(t, err)
	i := driver.Instance{Kind: "pi", Driver: d}
	first, err := reserveNativePath(i, cwd)
	require.That(t, err == nil && filepath.IsLocal(first) && filepath.Ext(first) == ".jsonl", first, err)
	second, err := reserveNativePath(i, cwd)
	require.That(t, err == nil && first != second, second, err)
	path, err := reserveNativePath(driver.Instance{Kind: "codex"}, cwd)
	require.That(t, err == nil && path == "", path, err)
}

type delayedRouteReader struct {
	driver.Driver
	reads []driver.Span
}

func (d *delayedRouteReader) ReadHistory(_ context.Context, _ driver.NativeKey, span driver.Span) (driver.History, error) {
	d.reads = append(d.reads, span)
	if len(d.reads) == 1 {
		return driver.History{}, driver.ErrHistory
	}
	return driver.History{Through: span.Through, Records: []driver.Record{{ID: span.Through}}}, nil
}

func TestStableSpanRetriesOnlySameCodexRange(t *testing.T) {
	key := driver.NativeKey{Kind: "codex"}
	span := driver.Span{After: "a", Through: "b"}
	d := new(delayedRouteReader)
	data, err := readStableSpan(t.Context(), d, key, span)
	require.That(t, err == nil && data.History.Through == "b" && len(d.reads) == 2 && d.reads[0] == span && d.reads[1] == span, data, d.reads, err)
	key.Kind = "pi"
	d = new(delayedRouteReader)
	_, err = readStableSpan(t.Context(), d, key, span)
	require.That(t, errors.Is(err, driver.ErrHistory) && len(d.reads) == 1, d.reads, err)
}
