package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestReserveNativePathIsPerPiDraft(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	d, err := newNativePi(t.TempDir(), "")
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

type delayedToolTail struct {
	driver.Driver
	reads int
}

func (d *delayedToolTail) ReadProjectedSpan(_ context.Context, _ driver.NativeKey, span driver.Span, _ session.SnapshotPreparation) (session.ProjectedSpan, error) {
	d.reads++
	if d.reads == 1 {
		return session.ProjectedSpan{
			History:      driver.History{Through: span.After, Fingerprint: "old"},
			UpdatedItems: []session.Item{{Role: "tool", ID: "call", ToolID: "call", HasResult: true}},
		}, nil
	}
	return session.ProjectedSpan{History: driver.History{Through: "reply", Fingerprint: "new"}}, nil
}

func TestStableSpanRetriesTailWithRepeatedToolResult(t *testing.T) {
	t.Parallel()
	d := new(delayedToolTail)
	key := driver.NativeKey{Kind: "agy"}
	data, err := readPreparedStableSpan(t.Context(), d, key, driver.Span{After: "prompt"}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, d.reads == 2 && data.History.Through == "reply", d.reads, data.History)
}

func TestStableSpanRetriesOnlySameCodexRange(t *testing.T) {
	t.Parallel()
	key := driver.NativeKey{Kind: "codex"}
	span := driver.Span{After: "a", Through: "b"}
	d := new(delayedRouteReader)
	data, err := readPreparedStableSpan(t.Context(), d, key, span, session.TimelinePreparation())
	require.That(t, err == nil && data.History.Through == "b" && len(d.reads) == 2 && d.reads[0] == span && d.reads[1] == span, data, d.reads, err)
	key.Kind = "pi"
	d = new(delayedRouteReader)
	_, err = readPreparedStableSpan(t.Context(), d, key, span, session.TimelinePreparation())
	require.That(t, errors.Is(err, driver.ErrHistory) && len(d.reads) == 1, d.reads, err)
}
