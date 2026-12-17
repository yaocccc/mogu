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

func TestImageHoverKitty(t *testing.T) {
	t.Setenv("DISPLAY", "")
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = []view.Item{{ID: "u", Role: "user", Text: "[image1]", Images: []view.Image{layerTestPNG}}}
	tb.dirty = true
	m.View()
	link := tb.doc.ImageLinks[0]
	point := tea.MouseMotionMsg{X: m.lay.mainX + link.Start, Y: m.lay.bodyTop + link.Row - tb.offset}
	var out strings.Builder
	stop := m.EnableImageHover(&out)
	id := m.kittyQueryID
	cmds := m.Init()().(tea.BatchMsg)
	require.That(t, id != 0 && cmds[1]().(tea.RawMsg).Msg == kittyQuery(id) && m.imageLayer == nil, "expected a single graphics query without X11")
	reply := func(id int, payload string) tea.Cmd {
		var decoder uv.EventDecoder
		_, msg := decoder.Decode(fmt.Appendf(nil, "\x1b_Gi=%d;%s\x1b\\", id, payload))
		return m.update(msg)
	}
	reply(id+1, "OK")
	m.update(point)
	require.That(t, m.imageHover == nil, "unrelated graphics response enabled preview")
	reply(id, "ENOTSUP")
	reply(id, "OK") // A completed probe cannot be revived.
	m.update(point)
	require.That(t, m.imageHover == nil, "a failed query without X11 should leave markers as text")
	stop()

	stop = m.EnableImageHover(&out)
	if cmd := reply(m.kittyQueryID, "OK"); cmd == nil || cmd().(tea.RawMsg).Msg != "\x1b[16t" {
		t.Fatal("missing cell size query after successful Kitty probe")
	}
	var decoder uv.EventDecoder
	_, cell := decoder.Decode([]byte("\x1b[6;16;13t"))
	m.update(cell)
	m.update(uv.CellSizeEvent{Width: 0, Height: 7})
	require.That(t, m.kitty.cell.Width == 13 && m.kitty.cell.Height == 16, "invalid cell dimensions")
	begin := func(t *testing.T) kittyReady {
		t.Helper()
		m.update(point)
		cmd := m.trackImageHover(m.imageHover)
		require.That(t, cmd != nil, "no asynchronous Kitty render")
		frame := cmd().(kittyReady)
		require.That(t, frame.data != "", "missing Kitty data")
		return frame
	}
	stale := begin(t)
	m.update(tea.MouseMotionMsg{})
	require.That(t, m.trackImageHover(stale) == nil, "late encoding reopened a dismissed hover")
	frame := begin(t)
	draw := m.trackImageHover(frame)
	firstID := m.kitty.id
	popup := m.push(&popup{title: "test"})
	m.View()
	got := osc52(t, draw)
	require.That(t, strings.Contains(got, frame.data+kittyDelete(firstID)), "overlay did not order Kitty deletion after drawing")
	m.pop(popup)
	m.View()
	t.Run("X11 fallback", func(t *testing.T) {
		layer, _ := fakeImageLayer(t)
		m.imageLayer = layer
		defer func() { m.imageLayer = nil }()
		frame := begin(t)
		draw := m.trackImageHover(frame)
		secondID := m.kitty.id
		reply(firstID, "EINVAL")
		require.That(t, firstID != secondID && layer.cancel == nil, "Kitty did not take priority or stale error selected fallback")
		reply(secondID, "EINVAL")
		require.That(t, layer.last.Image == layerTestPNG && strings.Contains(osc52(t, draw), kittyDelete(secondID)), "display failure did not clear Kitty and switch to X11")
	})
	stop()

	// Shutdown can also occur with a native preview still visible.
	stop = m.EnableImageHover(&out)
	reply(m.kittyQueryID, "OK")
	m.trackImageHover(begin(t))
	lastID, done := m.kitty.id, m.kitty.done
	stop()
	select {
	case <-done:
	default:
		t.Fatal("shutdown left a pending deletion blocked")
	}
	require.That(t, out.String() == kittyDelete(lastID), "shutdown did not release the active image")
}

func TestImageHover(t *testing.T) {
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
	point := func(index int) tea.MouseMotionMsg {
		link := tb.doc.ImageLinks[index]
		return tea.MouseMotionMsg{X: m.lay.mainX + link.Start, Y: m.lay.bodyTop + link.Row - tb.offset}
	}
	first, next := point(0), point(1)
	m.update(first)
	require.That(t, m.imageHover == nil, "scheduled a hover without the helper")
	layer, _ := fakeImageLayer(t)
	m.imageLayer = layer
	tb.dirty = true
	m.View()
	require.That(t, tb.doc.LineCount() == lines && layer.cancel == nil, "enabling hover changed transcript layout or started a process")
	cmd := m.update(first)
	require.That(t, cmd != nil && m.imageHover != nil, "missing delayed hover")
	old := m.imageHover
	m.update(tea.MouseMotionMsg{X: first.X + 1, Y: first.Y})
	require.That(t, m.imageHover == old, "moving within a marker restarted the timer")
	m.update(tea.MouseMotionMsg{X: first.X - 1, Y: first.Y})
	m.update(first)
	m.update(old)
	require.That(t, layer.cancel == nil, "stale timer launched the helper")
	m.update(m.imageHover)
	p := layer.last
	require.That(t, p.Image == layerTestPNG && p.X >= m.lay.mainX && p.X+p.Width <= m.lay.mainX+m.lay.mainW && p.Y >= first.Y+2 && p.Y+p.Height <= m.lay.bodyTop+m.lay.bodyHeight, "incorrect image or preview outside transcript")
	m.update(tea.MouseMotionMsg{X: first.X + len("[image1]"), Y: first.Y})
	require.That(t, m.imageHover == nil && layer.last == (imagePlacement{}), "preview remained after leaving the marker")
	m.update(first)
	m.update(m.imageHover)
	m.update(next)
	require.That(t, layer.last == (imagePlacement{}) && m.imageHover != nil, "previous image survived a marker change")
	m.update(m.imageHover)
	require.That(t, layer.last.Image == second, "second marker did not select the second attachment")
	m.update(tea.MouseWheelMsg{X: next.X, Y: next.Y, Button: tea.MouseWheelDown})
	require.That(t, m.imageHover == nil && layer.last == (imagePlacement{}), "scroll did not cancel preview")
	m.update(first)
	m.update(m.imageHover)
	popup := m.push(&popup{title: "test"})
	m.View()
	require.That(t, m.imageHover == nil && layer.last == (imagePlacement{}), "preview covers popup")
	m.pop(popup)
	tb.snapshot.Items[0].Text = strings.Repeat("a\n", 32) + "[image1]"
	tb.dirty, tb.follow = true, true
	m.View()
	bottom := point(0)
	m.update(bottom)
	m.update(m.imageHover)
	if p := layer.last; p.Image != layerTestPNG || p.Y < m.lay.bodyTop || p.Y+p.Height >= bottom.Y {
		t.Fatal("lower marker should open above the pointer")
	}
	m.cur = m.addTab("/other")
	m.View()
	require.That(t, m.imageHover == nil && layer.last == (imagePlacement{}), "preview survived tab switch")
}
