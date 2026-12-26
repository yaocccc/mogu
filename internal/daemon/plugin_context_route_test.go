package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

type contextRouteReader struct {
	driver.Driver
	reads  int
	body   string
	suffix string
}

func (*contextRouteReader) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{UnkeyedTurns: true}
}

func (d *contextRouteReader) ReadProjectedSpan(ctx context.Context, key driver.NativeKey, span driver.Span, p session.SnapshotPreparation) (session.ProjectedSpan, error) {
	d.reads++
	const initial = `{"type":"message","id":"system","message":{"role":"system","toolsAdded":[{"name":"list","description":"List files"}]}}
{"type":"message","id":"u","parentId":"system","message":{"role":"user","content":"private question"}}`
	body := d.body
	if body == "" {
		body = initial
	}
	rows, err := preparePiSpans(ctx, key.ID, body+d.suffix, []driver.Span{span}, p)
	if err != nil {
		return session.ProjectedSpan{}, err
	}
	return rows[0], nil
}

func pluginRouteDriver(t *testing.T, h *handle) *contextRouteReader {
	t.Helper()
	instance, ok := h.s.backends.Lookup(h.source)
	require.That(t, ok)
	return instance.Driver.(*contextRouteReader)
}

func TestPluginSessionContextRouteRetry(t *testing.T) {
	t.Parallel()
	d := &contextRouteReader{Driver: drivertest.New(drivertest.Config{Kind: "pi", Namespace: "second"})}
	reg, err := driver.NewRegistry(driver.Instance{ID: "second", Kind: "pi", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	h := &handle{s: &Server{ctx: t.Context(), backends: reg}, availability: "available", jobs: make(chan func(), 1)}
	w, err := h.routes.controller.Open(t.Context(), reg, "second", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	key := w.Source().Key
	h.routes.writer, h.routes.epoch = w, 1
	h.nativeRef = catalog.NativeRef{Key: key, Instance: "second", Availability: "available"}
	row, err := readRouteSpan(t.Context(), d, key, driver.Span{}, h.routePreparation(key))
	require.NoError(t, err)
	h.applyRouteHistory(row, true)
	original := h.routeContext.RecordedContext(key, "u")
	require.That(t, original != nil && len(original.Tools) == 1)

	appendStable := func(through string) {
		t.Helper()
		h.readRouteThrough(through)
		require.That(t, h.routes.history.active() && h.routeContext.RecordedContext(key, h.routes.tail) == nil)
		h.ops.Wait()
		select {
		case apply := <-h.jobs:
			apply()
		default:
			t.Fatal("missing route read completion")
		}
	}
	appendStable("a") // HistoryStable arrived before the entry was visible.
	require.That(t, !h.routes.history.active() && h.routes.tail == "u" && h.routeContext.RecordedContext(key, "u") == nil)
	require.That(t, row.RouteContext.RecordedContext(key, "u") == original)
	d.suffix = `
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"more"}}`
	appendStable("a")
	got := h.routeContext.RecordedContext(key, h.routes.tail)
	require.That(t, d.reads == 3 && h.routes.tail == "a" && got != nil && len(got.Tools) == 1 && got.Categories["assistant"] == 1)

	// A display-only native leaf follows the last public text record.
	d.suffix += `
{"type":"message","id":"a2","parentId":"a","message":{"role":"assistant","content":"next"}}
{"type":"custom_message","id":"ext","parentId":"a2","content":"note"}`
	valid := d.suffix
	d.suffix = strings.Replace(valid, "more", "edit", 1)
	appendStable("ext")
	require.That(t, h.routes.tail == "a" && h.routeContext.RecordedContext(key, "a") == nil)
	d.suffix = strings.Replace(valid, `"type":"custom_message","id":"ext"`, `"type":"message","message":{"role":"system"},"id":"ext"`, 1)
	appendStable("ext") // A non-public message is not a non-message cursor.
	require.That(t, h.routes.tail == "a")
	d.suffix = valid
	// A display-only cursor needs both the verified prefix and a whole,
	// available owner. A gap in either must leave the old cursor intact.
	prefix := h.routeContext
	h.routeContext = nil
	appendStable("ext")
	require.That(t, h.routes.tail == "a")
	h.routeContext = prefix
	h.availability = "history_unavailable"
	appendStable("ext")
	require.That(t, h.routes.tail == "a")
	h.availability = "available"
	appendStable("ext")
	got = h.routeContext.RecordedContext(key, h.routes.tail)
	require.That(t, h.routes.tail == "ext" && got != nil && got.Categories["assistant"] == 2 && got.Categories["extensions"] == 1)

	// No public record at all in the next suffix: do not replay the reply.
	d.suffix += `
{"type":"custom_message","id":"ext2","parentId":"ext","content":"more"}`
	appendStable("ext2")
	got = h.routeContext.RecordedContext(key, h.routes.tail)
	require.That(t, h.routes.tail == "ext2" && got != nil && got.Categories["assistant"] == 2 && got.Categories["extensions"] == 2)

	// Crossing the replay budget must not discard verified transcript rows
	// or lose the authenticated cursor for the following suffix.
	var long strings.Builder
	long.WriteString(d.suffix)
	parent := "ext2"
	for n := range 8192 {
		fmt.Fprintf(&long, "\n"+`{"type":"custom","id":"p%d","parentId":%q}`, n, parent)
		parent = fmt.Sprintf("p%d", n)
	}
	d.suffix = long.String() + `
{"type":"message","id":"a3","parentId":"p8191","message":{"role":"assistant","content":"saved"}}
{"type":"custom","id":"ext3","parentId":"a3"}`
	appendStable("ext3")
	require.That(t, h.routes.tail == "ext3" && h.routeContext.RecordedContext(key, "ext3") == nil &&
		h.state.Items[len(h.state.Items)-1].Text == "saved")
	valid = d.suffix + `
{"type":"custom","id":"ext4","parentId":"ext3"}`
	d.suffix = strings.Replace(valid, "saved", "edited", 1)
	appendStable("ext4")
	require.That(t, h.routes.tail == "ext3")
	d.suffix = valid
	appendStable("ext4")
	require.That(t, h.routes.tail == "ext4" && h.routeContext.RecordedContext(key, "ext4") == nil)
}

func TestPluginSessionContextRoute(t *testing.T) {
	t.Parallel()
	h, p := pluginColdFixture(t, privateStateDir(t))
	read := pluginContextRead(t, h, p)
	key := h.nativeRef.Key
	h.routeContext = nil
	d := pluginRouteDriver(t, h)
	before := d.reads
	d.body = ""
	row, err := readRouteSpan(t.Context(), d, key, driver.Span{}, h.routePreparation(key))
	require.NoError(t, err)
	h.installRouteHistory(row)
	h.publish()
	var got sessionStats
	raw := read(plugin.SnapshotContext, "", nil)
	require.NoError(t, json.Unmarshal(raw, &got))
	require.That(t, got.Recorded != nil && len(got.Recorded.Tools) == 1 && got.Recorded.Tools[0].Name == "list" && !bytes.Contains(raw, []byte("private")))
	got.Recorded = nil
	sessionOnly, err := json.Marshal(got)
	require.NoError(t, err)
	require.That(t, bytes.Equal(read(plugin.SnapshotSession, "", nil), sessionOnly))
	read(plugin.SnapshotContext, "unavailable", func() { h.routeContext = nil })
	h.routeContext = row.RouteContext
	require.That(t, d.reads == before+1, "plugin re-read the native branch")

	fallback := func() {
		t.Helper()
		require.That(t, bytes.Equal(read(plugin.SnapshotContext, "", nil), read(plugin.SnapshotSession, "", nil)))
	}
	h.routes.tail = "other"
	fallback()
	h.routes.tail = row.History.Through
	h.nativeRef.Key.Namespace = "other"
	read(plugin.SnapshotContext, "unavailable", nil)
	h.nativeRef.Key = key
	h.nativeRef.Key.Kind = "codex"
	read(plugin.SnapshotContext, "unavailable", nil)
	h.nativeRef.Key = key
	h.routeContext = h.routeContext.WithoutRecorded()
	fallback()
	h.routeContext = nil
	h.availability = "history_unavailable"
	partial, err := readRouteSpan(t.Context(), d, key, driver.Span{}, h.routePreparation(key))
	require.NoError(t, err)
	require.That(t, partial.RouteContext == nil)
}
