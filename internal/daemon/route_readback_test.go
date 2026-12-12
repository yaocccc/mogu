package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestReserveNativePathIsPerPiDraft(t *testing.T) {
	cwd := t.TempDir()
	d, err := pi.New(pi.Config{AgentDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	i := driver.Instance{Kind: "pi", Driver: d}
	first, err := reserveNativePath(i, cwd)
	if err != nil || !filepath.IsLocal(first) || filepath.Ext(first) != ".jsonl" {
		t.Fatal(first, err)
	}
	if second, err := reserveNativePath(i, cwd); err != nil || first == second {
		t.Fatal(second, err)
	}
	if path, err := reserveNativePath(driver.Instance{Kind: "codex"}, cwd); err != nil || path != "" {
		t.Fatal(path, err)
	}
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
	if err != nil || data.History.Through != "b" || len(d.reads) != 2 || d.reads[0] != span || d.reads[1] != span {
		t.Fatal(data, d.reads, err)
	}
	key.Kind = "pi"
	d = new(delayedRouteReader)
	if _, err := readStableSpan(t.Context(), d, key, span); !errors.Is(err, driver.ErrHistory) || len(d.reads) != 1 {
		t.Fatal(d.reads, err)
	}
}
