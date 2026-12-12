package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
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
	if id == 0 || cmds[1]().(tea.RawMsg).Msg != kittyQuery(id) || m.imageLayer != nil {
		t.Fatal("expected a single graphics query without X11")
	}
	reply := func(id int, payload string) tea.Cmd {
		var decoder uv.EventDecoder
		_, msg := decoder.Decode(fmt.Appendf(nil, "\x1b_Gi=%d;%s\x1b\\", id, payload))
		return m.update(msg)
	}
	reply(id+1, "OK")
	m.update(point)
	if m.imageHover != nil {
		t.Fatal("unrelated graphics response enabled preview")
	}
	reply(id, "ENOTSUP")
	reply(id, "OK") // A completed probe cannot be revived.
	m.update(point)
	if m.imageHover != nil {
		t.Fatal("a failed query without X11 should leave markers as text")
	}
	stop()

	stop = m.EnableImageHover(&out)
	if cmd := reply(m.kittyQueryID, "OK"); cmd == nil || cmd().(tea.RawMsg).Msg != "\x1b[16t" {
		t.Fatal("missing cell size query after successful Kitty probe")
	}
	var decoder uv.EventDecoder
	_, cell := decoder.Decode([]byte("\x1b[6;16;13t"))
	m.update(cell)
	m.update(uv.CellSizeEvent{Width: 0, Height: 7})
	if m.kitty.cell.Width != 13 || m.kitty.cell.Height != 16 {
		t.Fatal("invalid cell dimensions")
	}
	begin := func(t *testing.T) kittyReady {
		t.Helper()
		m.update(point)
		cmd := m.trackImageHover(m.imageHover)
		if cmd == nil {
			t.Fatal("no asynchronous Kitty render")
		}
		frame := cmd().(kittyReady)
		if frame.data == "" {
			t.Fatal("missing Kitty data")
		}
		return frame
	}
	stale := begin(t)
	m.update(tea.MouseMotionMsg{})
	if m.trackImageHover(stale) != nil {
		t.Fatal("late encoding reopened a dismissed hover")
	}
	frame := begin(t)
	draw := m.trackImageHover(frame)
	firstID := m.kitty.id
	popup := m.push(&popup{title: "test"})
	m.View()
	if got := osc52(t, draw); !strings.Contains(got, frame.data+kittyDelete(firstID)) {
		t.Fatal("overlay did not order Kitty deletion after drawing")
	}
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
		if firstID == secondID || layer.cancel != nil {
			t.Fatal("Kitty did not take priority or stale error selected fallback")
		}
		reply(secondID, "EINVAL")
		if layer.last.Image != layerTestPNG || !strings.Contains(osc52(t, draw), kittyDelete(secondID)) {
			t.Fatal("display failure did not clear Kitty and switch to X11")
		}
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
	if out.String() != kittyDelete(lastID) {
		t.Fatal("shutdown did not release the active image")
	}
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
	if len(tb.doc.ImageLinks) != 2 {
		t.Fatal("missing attachment markers")
	}
	point := func(index int) tea.MouseMotionMsg {
		link := tb.doc.ImageLinks[index]
		return tea.MouseMotionMsg{X: m.lay.mainX + link.Start, Y: m.lay.bodyTop + link.Row - tb.offset}
	}
	first, next := point(0), point(1)
	m.update(first)
	if m.imageHover != nil {
		t.Fatal("scheduled a hover without the helper")
	}
	layer, _ := fakeImageLayer(t)
	m.imageLayer = layer
	tb.dirty = true
	m.View()
	if tb.doc.LineCount() != lines || layer.cancel != nil {
		t.Fatal("enabling hover changed transcript layout or started a process")
	}
	if cmd := m.update(first); cmd == nil || m.imageHover == nil {
		t.Fatal("missing delayed hover")
	}
	old := m.imageHover
	m.update(tea.MouseMotionMsg{X: first.X + 1, Y: first.Y})
	if m.imageHover != old {
		t.Fatal("moving within a marker restarted the timer")
	}
	m.update(tea.MouseMotionMsg{X: first.X - 1, Y: first.Y})
	m.update(first)
	m.update(old)
	if layer.cancel != nil {
		t.Fatal("stale timer launched the helper")
	}
	m.update(m.imageHover)
	p := layer.last
	if p.Image != layerTestPNG || p.X < m.lay.mainX || p.X+p.Width > m.lay.mainX+m.lay.mainW ||
		p.Y < first.Y+2 || p.Y+p.Height > m.lay.bodyTop+m.lay.bodyHeight {
		t.Fatal("incorrect image or preview outside transcript")
	}
	m.update(tea.MouseMotionMsg{X: first.X + len("[image1]"), Y: first.Y})
	if m.imageHover != nil || layer.last != (imagePlacement{}) {
		t.Fatal("preview remained after leaving the marker")
	}
	m.update(first)
	m.update(m.imageHover)
	m.update(next)
	if layer.last != (imagePlacement{}) || m.imageHover == nil {
		t.Fatal("previous image survived a marker change")
	}
	m.update(m.imageHover)
	if layer.last.Image != second {
		t.Fatal("second marker did not select the second attachment")
	}
	m.update(tea.MouseWheelMsg{X: next.X, Y: next.Y, Button: tea.MouseWheelDown})
	if m.imageHover != nil || layer.last != (imagePlacement{}) {
		t.Fatal("scroll did not cancel preview")
	}
	m.update(first)
	m.update(m.imageHover)
	popup := m.push(&popup{title: "test"})
	m.View()
	if m.imageHover != nil || layer.last != (imagePlacement{}) {
		t.Fatal("preview covers popup")
	}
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
	if m.imageHover != nil || layer.last != (imagePlacement{}) {
		t.Fatal("preview survived tab switch")
	}
}
