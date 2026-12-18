package tui

import (
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func imagePopupFixture(t *testing.T) (*Model, *fakeDaemon, string) {
	t.Helper()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	m.target.stat = func(path string) (fs.FileInfo, error) {
		t.Fatalf("looked for daemon path on client: %q", path)
		return nil, fs.ErrNotExist
	}
	m.info.Features = []string{proto.FeatureFilePreview}
	tb.snapshot.Items = []view.Item{
		{ID: "u", Role: "user", Text: "[image1]", Images: []view.Image{layerTestPNG}},
		{ID: "a", Role: "assistant", Text: "结果 `out/pic.PNG`"},
	}
	tb.dirty = true
	layer, log := fakeImageLayer(t)
	m.imageLayer = layer
	d.on(proto.MethodFSPreview, func(proto.Frame) (any, *proto.Error) {
		return proto.FSPreviewResult{MIMEType: "image/png", Data: layerTestPNG.Data}, nil
	})
	return m, d, log
}

func previewPoint(t *testing.T, m *Model, label string) tea.Mouse {
	t.Helper()
	x, y := cellOf(t, m, label)
	return tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}
}

func previewClick(t *testing.T, m *Model, p tea.Mouse) {
	t.Helper()
	clickAt(t, m, p.X, p.Y)
	drain(t, m, m.update(tea.MouseReleaseMsg(p)))
}

func TestImageClickPopup(t *testing.T) {
	m, d, log := imagePopupFixture(t)
	p := previewPoint(t, m, "[image1]")
	previewClick(t, m, p)
	rows := rowsOf(m)
	require.That(t, strings.Contains(strings.Join(rows, "\n"), "Esc 或点击关闭"), "missing popup close hint after attachment click")
	x, y, right, bottom := -1, -1, -1, -1
	for i, row := range rows {
		if strings.Contains(row, "╭─ image1 ") {
			y = i
			x = ansi.StringWidth(row[:strings.LastIndex(row, "╭")])
			if j := strings.LastIndex(row, "╮"); j >= 0 {
				right = ansi.StringWidth(row[:j])
			}
		}
		if y >= 0 && strings.Contains(row, "╰") && ansi.StringWidth(row[:strings.LastIndex(row, "╰")]) == x {
			bottom = i
			break
		}
	}
	require.Thatf(t, x >= 0 && right > x && bottom > y && y >= 0, "missing titled border: %s", screen(m))
	require.That(t, x+right >= m.width-2 && x+right <= m.width && y+bottom >= m.height-2 && y+bottom <= m.height, "window not centered on terminal")
	a := layerCommand(t, log, 1)
	require.That(t, a["action"] == "add", "missing add")
	ax, ay := int(a["x"].(float64)), int(a["y"].(float64))
	require.That(t, ax > x && ay > y && ax+int(a["max_width"].(float64)) <= right && ay+int(a["max_height"].(float64)) < bottom, "placement crosses frame or hint")
	press(t, m, key('z'))
	m.update(tea.PasteMsg{Content: "paste"})
	require.That(t, m.cur.editor.Value() == "" && strings.Contains(screen(m), "Esc 或点击关闭"), "input escaped the modal")
	press(t, m, key(tea.KeyEsc))
	require.That(t, !strings.Contains(screen(m), "Esc") && layerCommand(t, log, 2)["action"] == "remove", "Esc did not close and clear")
	previewClick(t, m, p)
	require.That(t, layerCommand(t, log, 3)["action"] == "add")
	previewClick(t, m, tea.Mouse{X: m.width / 2, Y: m.height / 2, Button: tea.MouseLeft})
	require.That(t, !strings.Contains(screen(m), "Esc") && layerCommand(t, log, 4)["action"] == "remove", "click did not close and clear")
	noQueuedRequest(t, d)
}

func TestAssistantImageClick(t *testing.T) {
	m, d, log := imagePopupFixture(t)
	p := previewPoint(t, m, "out/pic.PNG")
	noQueuedRequest(t, d)
	previewClick(t, m, p)
	frames := queued(d)
	require.Thatf(t, len(frames) == 1 && frames[0].Method == proto.MethodFSPreview, "want exactly one fs.preview, got %v", frames)
	var v proto.FSPreviewParams
	require.NoError(t, json.Unmarshal(frames[0].Params, &v))
	require.Thatf(t, v.Session == "a" && v.Path == "out/pic.PNG" && v.BindingEpoch != nil && *v.BindingEpoch == 0, "params: %s", frames[0].Params)
	require.That(t, strings.Contains(screen(m), "╭─ pic.PNG") && layerCommand(t, log, 1)["action"] == "add")
}

func TestImageHoverPointerOnly(t *testing.T) {
	m, d, _ := imagePopupFixture(t)
	for _, label := range []string{"[image1]", "out/pic.PNG"} {
		p := previewPoint(t, m, label)
		// Execute commands including timers: even a delayed hover must not draw.
		drain(t, m, m.update(tea.MouseMotionMsg{X: p.X, Y: p.Y}))
		m.Update(tea.MouseMotionMsg{X: p.X, Y: p.Y})
		require.Thatf(t, m.pointerShape == pointerHand, "%s: expected hand, got %s", label, m.pointerShape)
		m.Update(tea.MouseMotionMsg{X: p.X - 1, Y: p.Y})
		require.That(t, m.pointerShape != pointerHand, "hand stuck")
	}
	require.That(t, m.imageLayer.cancel == nil, "hover started helper")
	noQueuedRequest(t, d)
}

func TestImageDragCopiesWithoutPreview(t *testing.T) {
	m, d, _ := imagePopupFixture(t)
	for _, label := range []string{"[image1]", "out/pic.PNG"} {
		p := previewPoint(t, m, label)
		text, ok := selectionDrag(t, m, p.X, p.Y, p.X+len(label)-1, p.Y)
		require.Thatf(t, ok && text == label, "drag copied %q instead of %q", text, label)
		require.That(t, !strings.Contains(screen(m), "Esc 或点击关闭") && m.imageLayer.cancel == nil)
		noQueuedRequest(t, d)
	}
}

func TestImagePreviewUnavailable(t *testing.T) {
	for _, tc := range []struct{ name, label string }{
		{"no helper", "[image1]"}, {"no helper", "out/pic.PNG"}, {"no feature", "out/pic.PNG"}, {"no subscription", "out/pic.PNG"},
	} {
		t.Run(tc.name+"/"+tc.label, func(t *testing.T) {
			m, d, _ := imagePopupFixture(t)
			switch tc.name {
			case "no helper":
				m.imageLayer = nil
			case "no feature":
				m.info.Features = nil
			case "no subscription":
				m.cur.ready = false
			}
			// A path that cannot be previewed stays an ordinary file target:
			// the hand and the local open-or-copy click are unchanged.
			file, resolved := tc.label != "[image1]", ""
			m.target.stat = func(path string) (fs.FileInfo, error) {
				resolved = path
				return nil, fs.ErrNotExist
			}
			p := previewPoint(t, m, tc.label)
			m.Update(tea.MouseMotionMsg{X: p.X, Y: p.Y})
			require.Thatf(t, (m.pointerShape == pointerHand) == file, "pointer %q", m.pointerShape)
			previewClick(t, m, p)
			require.That(t, !strings.Contains(screen(m), "Esc 或点击关闭"), "opened without capability")
			require.Thatf(t, strings.HasSuffix(resolved, "out/pic.PNG") == file, "file click resolved %q", resolved)
			noQueuedRequest(t, d)
		})
	}
}

func TestImagePopupResize(t *testing.T) {
	m, _, log := imagePopupFixture(t)
	m.setLanguage(i18n.English)
	checkGeometry(t, m, 36, 14)
	previewClick(t, m, previewPoint(t, m, "[image1]"))
	require.That(t, strings.Contains(screen(m), "Esc or click to close"))
	require.That(t, layerCommand(t, log, 1)["action"] == "add")
	checkGeometry(t, m, 8, 4)
	require.That(t, layerCommand(t, log, 2)["action"] == "remove")
	checkGeometry(t, m, 100, 30)
	require.That(t, !strings.Contains(screen(m), "Esc or click to close"))
}

func TestAssistantImageRejected(t *testing.T) {
	for _, tc := range []struct {
		name, mime, data string
		err              *proto.Error
	}{
		{"non-image", "text/html", layerTestPNG.Data, nil},
		{"wrong mime", "image/jpeg", layerTestPNG.Data, nil},
		{"bad data", "image/png", "bad!", nil},
		{"oversized", "image/gif", base64.StdEncoding.EncodeToString([]byte("GIF89a\x00\x20\x00\x20\x00\x00\x00")), nil},
		{"outside cwd", "", "", &proto.Error{Code: "denied", Message: "outside cwd"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d, _ := imagePopupFixture(t)
			d.on(proto.MethodFSPreview, func(proto.Frame) (any, *proto.Error) {
				return proto.FSPreviewResult{MIMEType: tc.mime, Data: tc.data}, tc.err
			})
			previewClick(t, m, previewPoint(t, m, "out/pic.PNG"))
			frames := queued(d)
			require.That(t, len(frames) == 1 && frames[0].Method == proto.MethodFSPreview)
			require.That(t, strings.Contains(screen(m), "无法预览图片") && m.imageLayer.cancel == nil)
		})
	}
}

// Complete the wire call, but hold its event until the test delivers it.
func pendingImage(t *testing.T, m *Model, d *fakeDaemon) client.Message {
	t.Helper()
	p := previewPoint(t, m, "out/pic.PNG")
	clickAt(t, m, p.X, p.Y)
	noQueuedRequest(t, d)
	cmd := releaseAt(m, p.X, p.Y)
	require.That(t, cmd != nil && cmd() == nil, "missing ordered call")
	f := req(t, d)
	require.That(t, f.Method == proto.MethodFSPreview)
	require.That(t, strings.Contains(screen(m), "加载中") && m.imageLayer.cancel == nil)
	select {
	case reply := <-m.conn.Events():
		return reply
	case <-time.After(2 * time.Second):
		t.Fatal("no fs.preview reply")
	}
	return client.Message{}
}

func TestAssistantImageLateReply(t *testing.T) {
	for _, mode := range []string{"close", "same path reopened", "switch tab", "binding changed", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			m, d, _ := imagePopupFixture(t)
			reply := pendingImage(t, m, d)
			switch mode {
			case "close":
				previewClick(t, m, tea.Mouse{Button: tea.MouseLeft})
			case "same path reopened":
				press(t, m, key(tea.KeyEsc))
				pendingImage(t, m, d)
			case "switch tab":
				focusLive(t, m, d, "b")
				drain(t, m, focusTab(m, "a"))
			case "binding changed":
				m.cur.epoch++
			case "disconnect":
				m.dropConnection()
				require.That(t, strings.Contains(screen(m), "无法预览图片"))
				return
			}
			drain(t, m, m.receive(reply))
			require.That(t, m.imageLayer.cancel == nil, "stale response started helper")
			noQueuedRequest(t, d)
		})
	}
}

func TestAssistantImageScrolledMarkdown(t *testing.T) {
	m, d, log := imagePopupFixture(t)
	m.cur.epoch = 7
	m.cur.snapshot.Items[1].Text = strings.Repeat("说明\n\n", 40) + "![截图](/project/output.png)"
	m.cur.dirty, m.cur.follow = true, true
	p := previewPoint(t, m, "截图")
	require.That(t, m.cur.offset > 0)
	previewClick(t, m, p)
	frames := queued(d)
	require.That(t, len(frames) == 1 && frames[0].Method == proto.MethodFSPreview)
	var params proto.FSPreviewParams
	require.NoError(t, json.Unmarshal(frames[0].Params, &params))
	require.That(t, params.BindingEpoch != nil && *params.BindingEpoch == 7 && params.Path == "/project/output.png")
	require.That(t, layerCommand(t, log, 1)["action"] == "add")
}
