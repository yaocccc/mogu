package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDraftProjectCommand(t *testing.T) {
	m, d := wideFixture(t)
	projectDaemon(d, []proto.Project{{Name: "alpha", Cwd: "/alpha"}, {Name: "project", Cwd: "/project"}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	expect(t, d, proto.MethodProjectsList, nil)
	saved := m.cur
	typeText(t, m, "/project")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodProjectsList, nil)
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	expect(t, d, proto.MethodProjectsUse, nil)
	require.That(t, m.opts.Cwd == "/alpha" && m.cur == saved && saved.cwd == "/alpha" && saved.editor.Value() == "")
}

func TestDraftProjectPicker(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) {
		t.Error("draft selection created a backend session")
		return nil, nil
	})
	projectDaemon(d, []proto.Project{{Name: "alpha", Cwd: "/alpha"}, {Name: "project", Cwd: "/project"}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	expect(t, d, proto.MethodProjectsList, nil)
	saved := m.cur
	press(t, m, key('n', tea.ModCtrl))
	open := func(w, h int) (int, int) {
		checkGeometry(t, m, w, h)
		for y, row := range rowsOf(m) {
			if before, _, ok := strings.Cut(row, "project ⌄"); ok && y >= m.lay.bodyTop && ansi.StringWidth(before) >= m.lay.mainX && ansi.StringWidth(before) < m.lay.mainX+m.lay.mainW {
				x := ansi.StringWidth(before) + 3
				require.That(t, m.pointerShapeAt(x, y) == pointerHand)
				clickAt(t, m, x, y)
				require.That(t, m.picker != nil)
				expect(t, d, proto.MethodProjectsList, nil)
				checkGeometry(t, m, w, h)
				b, l := m.pickerBox(), m.lay
				t.Logf("%dx%d hidden=%v PTY target (%d,%d), picker %+v", w, h, m.sideHidden, x+1, y+1, b)
				require.That(t, b.x == l.mainX+(l.mainW-b.width)/2 && b.y == l.bodyTop+(l.bodyHeight-b.height)/2)
				return x, y
			}
		}
		t.Fatal("missing draft project selector")
		return 0, 0
	}
	open(106, 36)
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.picker == nil)
	m.sideHidden = true
	open(28, 20)
	clickAt(t, m, 0, 0)
	require.That(t, m.picker == nil)
	m.sideHidden = false
	x, y := open(106, 36)
	saved.editor.SetValue("saved [image1]")
	saved.images = []view.Image{imgA}
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	expect(t, d, proto.MethodProjectsUse, nil)
	require.That(t, !slices.Contains(methods(d), proto.MethodSessionsList), "project switch reloaded all-project history")
	require.That(t, m.picker == nil && m.cur == saved && saved.editor.Value() == "saved [image1]" && len(saved.images) == 1 && saved.images[0] == imgA && saved.cwd == "/alpha" && m.View().Cursor != nil)
	// The shorter project name leaves the old left edge outside the selector.
	require.That(t, m.pointerShapeAt(x-3, y) != pointerHand)
	clickAt(t, m, x-3, y)
	require.That(t, m.picker == nil)
	require.That(t, m.pointerShapeAt(x, y) == pointerHand)
	clickAt(t, m, x, y)
	require.That(t, m.picker != nil && saved.editor.Value() == "saved [image1]" && len(saved.images) == 1 && saved.images[0] == imgA)
	expect(t, d, proto.MethodProjectsList, nil)
}
