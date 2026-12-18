package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestImagePreviewKitty(t *testing.T) {
	t.Setenv("DISPLAY", "")
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = []view.Item{{ID: "u", Role: "user", Text: "[image1]", Images: []view.Image{layerTestPNG}}}
	tb.dirty = true
	m.View()
	point := previewPoint(t, m, "[image1]")
	var out strings.Builder
	stop := m.EnableImagePreview(&out)
	id := m.kittyQueryID
	cmds := m.Init()().(tea.BatchMsg)
	require.That(t, id != 0 && cmds[1]().(tea.RawMsg).Msg == kittyQuery(id) && m.imageLayer == nil, "expected a single graphics query without X11")
	reply := func(id int, payload string) tea.Cmd {
		var decoder uv.EventDecoder
		_, msg := decoder.Decode(fmt.Appendf(nil, "\x1b_Gi=%d;%s\x1b\\", id, payload))
		return m.update(msg)
	}
	reply(id+1, "OK")
	previewClick(t, m, point)
	require.That(t, m.preview == nil, "unrelated graphics response enabled preview")
	reply(id, "ENOTSUP")
	reply(id, "OK") // A completed probe cannot be revived.
	previewClick(t, m, point)
	require.That(t, m.preview == nil, "a failed query without X11 should leave markers as text")
	stop()

	var probe int
	enable := func(t *testing.T) {
		t.Helper()
		stop = m.EnableImagePreview(&out)
		probe = m.kittyQueryID
		if cmd := reply(probe, "OK"); cmd == nil || cmd().(tea.RawMsg).Msg != "\x1b[16t" {
			t.Fatal("missing cell size query after successful Kitty probe")
		}
	}
	enable(t)
	var decoder uv.EventDecoder
	_, cell := decoder.Decode([]byte("\x1b[6;16;13t"))
	m.update(cell)
	m.update(uv.CellSizeEvent{Width: 0, Height: 7})
	require.That(t, m.kitty.cell.Width == 13 && m.kitty.cell.Height == 16, "invalid cell dimensions")
	begin := func(t *testing.T) imageReady {
		t.Helper()
		clickAt(t, m, point.X, point.Y)
		cmd := m.update(tea.MouseReleaseMsg(point))
		require.That(t, cmd != nil, "no asynchronous Kitty render")
		frame := cmd().(imageReady)
		require.That(t, frame.data != "", "missing Kitty data")
		return frame
	}
	stale := begin(t)
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.update(stale) == nil, "late encoding reopened a dismissed preview")
	query := func(t *testing.T, cmd tea.Cmd) int {
		t.Helper()
		got := osc52(t, cmd)
		_, body, _ := strings.Cut(got, "\x1b_G")
		var syncID int
		_, err := fmt.Sscanf(body, "a=q,i=%d", &syncID)
		if err != nil || syncID == 0 || strings.Count(got, "\x1b_G") != 1 || !strings.Contains(got, kittyQuery(syncID)) {
			t.Fatalf("before sync reply want only one query, got %q", got)
		}
		require.That(t, syncID != probe && syncID != m.kitty.id, "sync reused probe or image ID")
		return syncID
	}
	// Esc can beat even the command that writes the query.
	cmd := m.update(begin(t))
	press(t, m, key(tea.KeyEsc))
	old := query(t, cmd)
	require.That(t, reply(old, "OK") == nil && !strings.Contains(screen(m), "Esc 或点击关闭"), "closed preview drew an image")

	frame := begin(t)
	require.That(t, strings.Contains(screen(m), "加载中…"))
	syncID := query(t, m.update(frame))
	final := screen(m)
	require.That(t, syncID != old && !strings.Contains(final, "加载中…") && strings.Contains(final, "Esc 或点击关闭"))
	firstID := m.kitty.id
	for _, other := range []int{old, probe, firstID} {
		require.That(t, reply(other, "OK") == nil && reply(other, "EINVAL") == nil, "unrelated reply triggered preview")
	}
	draw := reply(syncID, "OK")
	require.That(t, draw != nil && reply(syncID, "OK") == nil && reply(syncID, "EINVAL") == nil && screen(m) == final, "sync reply must draw once without changing the popup")
	press(t, m, key(tea.KeyEsc))
	got := osc52(t, draw)
	require.That(t, got == frame.data+kittyDelete(firstID), "fast Esc did not order deletion after the single draw")

	syncID = query(t, m.update(begin(t)))
	m.cur = m.addTab("/other")
	require.That(t, reply(syncID, "OK") == nil, "tab switch did not cancel pending draw")
	m.cur = tb
	m.View()
	frame = begin(t)
	draw = reply(query(t, m.update(frame)), "OK")
	popup := m.push(&popup{title: "test"})
	m.View()
	require.That(t, strings.Contains(osc52(t, draw), frame.data+kittyDelete(m.kitty.id)), "overlay did not order Kitty deletion after drawing")
	m.pop(popup)
	m.View()
	t.Run("X11 fallback", func(t *testing.T) {
		layer, _ := fakeImageLayer(t)
		m.imageLayer = layer
		defer func() { m.imageLayer = nil }()
		frame := begin(t)
		draw := reply(query(t, m.update(frame)), "OK")
		secondID := m.kitty.id
		reply(firstID, "EINVAL")
		require.That(t, firstID != secondID && layer.cancel == nil, "Kitty did not take priority or stale error selected fallback")
		reply(secondID, "EINVAL")
		require.That(t, layer.last.Image == layerTestPNG && osc52(t, draw) == frame.data+kittyDelete(secondID), "display failure did not clear Kitty and switch to X11")
	})
	stop()
	t.Run("sync error with X11", func(t *testing.T) {
		enable(t)
		defer stop()
		layer, _ := fakeImageLayer(t)
		m.imageLayer = layer
		syncID := query(t, m.update(begin(t)))
		require.That(t, layer.cancel == nil && reply(syncID, "EINVAL") == nil && layer.last.Image == layerTestPNG, "sync failure did not switch to X11")
		require.That(t, reply(syncID, "OK") == nil, "late success after fallback triggered a draw")
	})

	for _, stage := range []string{"sync", "draw"} {
		enable(t)
		syncID = query(t, m.update(begin(t)))
		if stage == "sync" {
			require.That(t, reply(syncID, "EINVAL") == nil && reply(syncID, "OK") == nil, "failed sync still drew an image")
		} else {
			draw = reply(syncID, "OK")
			box := m.preview.box
			before := strings.Split(screen(m), "\n")
			reply(m.kitty.id, "EINVAL")
			after := strings.Split(screen(m), "\n")
			for y := box.Y; y < box.Y+box.Height; y++ {
				require.Thatf(t, before[y] == after[y], "display error overwrote image row %d", y)
			}
			require.That(t, strings.Contains(osc52(t, draw), "a=d"))
		}
		require.Thatf(t, strings.Contains(screen(m), "无法预览图片"), "missing %s failure", stage)
		stop()
	}

	// Shutdown can also occur with a native preview still visible.
	enable(t)
	reply(query(t, m.update(begin(t))), "OK")
	lastID, done := m.kitty.id, m.kitty.done
	stop()
	select {
	case <-done:
	default:
		t.Fatal("shutdown left a pending deletion blocked")
	}
	require.That(t, out.String() == kittyDelete(lastID), "shutdown did not release the active image")
}

func TestImagePopupAttachmentSelection(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	second := layerTestPNG
	second.Data += "\n" // same valid PNG, distinct attachment
	tb.snapshot.Items = []view.Item{
		{ID: "u", Role: "user", Text: "图片 [image1] [image2]", Images: []view.Image{layerTestPNG, second}},
	}
	tb.dirty = true
	m.View()
	lines := tb.doc.LineCount()
	require.That(t, len(tb.doc.ImageLinks) == 2, "missing attachment markers")

	layer, _ := fakeImageLayer(t)
	m.imageLayer = layer
	tb.dirty = true
	p := previewPoint(t, m, "[image2]")
	require.That(t, tb.doc.LineCount() == lines && layer.cancel == nil, "enabling preview changed layout or started a process")
	previewClick(t, m, p)
	require.That(t, layer.last.Image == second, "wrong attachment")
	popup := m.push(&popup{title: "test"})
	m.View()
	require.That(t, layer.last == (imagePlacement{}), "preview covers another popup")
	m.pop(popup)
	tb.snapshot.Items[0].Text = strings.Repeat("a\n", 60) + "[image1]"
	tb.dirty, tb.follow = true, true
	p = previewPoint(t, m, "[image1]")
	require.That(t, tb.offset > 0)
	previewClick(t, m, p)
	require.That(t, layer.last.Image == layerTestPNG)
	m.cur = m.addTab("/other")
	m.View()
	require.That(t, layer.last == (imagePlacement{}), "preview survived tab switch")
}
