package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Clipboard paste (app.clipboard.pasteImage, Ctrl+V) reads the system
// clipboard off the UI loop (clipboard.go):
// images become attachments shown as [imageN] markers, copied files images
// or @path references, text is inserted as is. A marker drives what is sent:
// deleting it drops the image. Without a native helper the terminal
// clipboard (OSC 52) is asked instead, for text only.

var imageMarker = regexp.MustCompile(`\[image([1-9][0-9]*)\]`)

const (
	// promptFrameLimit is the daemon's WebSocket read limit (server.go); a
	// larger request frame would drop the connection.
	promptFrameLimit = 16 << 20
	// promptFrameSlack covers the frame envelope (id, method) around params.
	promptFrameSlack = 4 << 10
	// terminalPasteWait bounds how long an OSC 52 answer is accepted.
	terminalPasteWait = 5 * time.Second
)

// pasteAnchor is the caret when Ctrl+V was pressed; typing continues while
// the clipboard is read, so the insertion point is mapped onto the new text.
type pasteAnchor struct {
	text   string
	offset int
	home   bool
	rev    uint64
}

func (a pasteAnchor) valid(m *Model, t *tab) bool {
	if !a.home {
		return !m.showDashboard(t)
	}
	return m.cur == t && m.showDashboard(t) && !m.sideFocus && m.top() == nil &&
		t.editor.Revision() == a.rev && t.editor.CursorOffset() == a.offset
}

func (a pasteAnchor) position(current string) int {
	old, next := []rune(a.text), []rune(current)
	prefix := 0
	for prefix < len(old) && prefix < len(next) && old[prefix] == next[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(old)-prefix && suffix < len(next)-prefix && old[len(old)-1-suffix] == next[len(next)-1-suffix] {
		suffix++
	}
	if a.offset <= prefix {
		return a.offset
	}
	if a.offset >= len(old)-suffix {
		return max(0, min(len(next), a.offset+len(next)-len(old)))
	}
	return prefix
}

// clipboardRead is a finished native clipboard read for tab.
type clipboardRead struct {
	tab     int
	gen     uint64
	anchor  pasteAnchor
	content ClipboardContent
	err     error
}

// terminalPaste waits for the OSC 52 answer of one fallback read.
type terminalPaste struct {
	tab    int
	gen    uint64
	anchor pasteAnchor
	until  time.Time
}

// pasteClipboard starts a native read; sending waits for it (bounded by the
// reader's own timeout).
func (m *Model) pasteClipboard(t *tab) tea.Cmd {
	m.sel = mouseSelection{}
	text, cursor := t.editor.ValueAndCursor()
	anchor := pasteAnchor{text: text, offset: cursor, home: m.showDashboard(t), rev: t.editor.Revision()}
	t.pasting++
	id, gen, read, life := t.id, t.pasteGen, m.readClipboard, m.ctx
	if read == nil {
		read = ReadClipboard
	}
	return func() tea.Msg {
		c, err := read(life)
		return clipboardRead{tab: id, gen: gen, anchor: anchor, content: c, err: err}
	}
}

var pasteLineEndings = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func cleanPasteText(text string) string {
	// Normalize line endings before Clean strips lone carriage returns.
	return render.Clean(pasteLineEndings.Replace(text))
}

func (m *Model) clipboardDone(v clipboardRead) tea.Cmd {
	t := m.byID(v.tab)
	if t == nil || t.pasteGen != v.gen {
		return nil // closed or cleared meanwhile
	}
	t.pasting = max(0, t.pasting-1)
	if !v.anchor.valid(m, t) {
		return nil
	}
	switch {
	case errors.Is(v.err, ErrClipboardUnavailable) || errors.Is(v.err, ErrClipboardEmpty):
		// The terminal may still hold text (OSC 52); its answer carries no
		// tab, so remember who asked and for how long.
		m.termPaste = &terminalPaste{tab: t.id, gen: t.pasteGen, anchor: v.anchor, until: time.Now().Add(terminalPasteWait)}
		return tea.ReadClipboard
	case v.err != nil:
		return m.warn(m.tr("Clipboard: ", "剪贴板：") + v.err.Error())
	}
	return m.insertPaste(t, v.anchor, cleanPasteText(v.content.Text), v.content.Images)
}

// terminalClipboard inserts the OSC 52 answer into the tab that asked.
func (m *Model) terminalClipboard(v tea.ClipboardMsg) tea.Cmd {
	w := m.termPaste
	m.termPaste = nil
	if w == nil || time.Now().After(w.until) {
		return nil
	}
	t := m.byID(w.tab)
	if t == nil || t.pasteGen != w.gen || !w.anchor.valid(m, t) {
		return nil
	}
	if v.Content == "" {
		return m.notice(m.tr("The clipboard has no image, file or text", "剪贴板中没有图片、文件或文本"))
	}
	return m.insertPaste(t, w.anchor, cleanPasteText(v.Content), nil)
}

func (m *Model) frameLimit() int {
	if m.promptLimit > 0 {
		return m.promptLimit
	}
	return promptFrameLimit
}

// insertPaste attaches images (as [imageN] markers) and text at the anchor,
// keeping the caret where newer typing left it.
func (m *Model) insertPaste(t *tab, anchor pasteAnchor, text string, images []view.Image) tea.Cmd {
	limit := m.frameLimit()
	t.clearUnreferencedImages(limit)
	if len(images) > 0 {
		size := 0
		for _, img := range images {
			size += len(img.Data) + len(img.MimeType)
		}
		_, sent := referencedImages(t.editor.Value(), t.images)
		for _, img := range sent {
			size += len(img.Data) + len(img.MimeType)
		}
		if size+promptFrameSlack > limit {
			m.warn(fmt.Sprintf(m.tr("Images exceed the %d MiB message limit; not attached", "图片超过单条消息 %d MiB 上限，未附加"), promptFrameLimit>>20))
			images = nil
		}
	}
	var start tea.Cmd
	if anchor.home && (text != "" || len(images) != 0) {
		start = m.startInput(text)
		if m.cur != t {
			t, anchor = m.cur, pasteAnchor{}
		}
	}
	var parts []string
	for _, img := range images {
		t.images = append(t.images, img)
		parts = append(parts, fmt.Sprintf("[image%d]", len(t.images)))
	}
	ins := strings.Join(parts, " ")
	if text != "" {
		if ins != "" {
			ins += " "
		}
		ins += text
	}
	if ins == "" {
		return nil
	}
	value, cursor := t.editor.ValueAndCursor()
	pos := anchor.position(value)
	n := len([]rune(ins))
	t.editor.CompleteRange(pos, pos, ins, n)
	// Do not pull the caret back if typing continued during the read.
	if cursor != pos {
		if cursor > pos {
			cursor += n
		}
		t.editor.CompleteRange(cursor, cursor, "", 0)
	}
	t.recall = -1
	t.dirty = true
	return tea.Batch(start, m.updateCompletion(t))
}

// clearImages drops attachments and ignores clipboard reads in flight.
func (t *tab) clearImages() {
	t.images = nil
	t.cancelPaste()
}

func (t *tab) cancelPaste() {
	t.pasting = 0
	t.pasteGen++
}

// Keep attachments reachable through undo without renumbering other slots.
func (t *tab) clearUnreferencedImages(limit int) {
	if len(t.images) == 0 {
		return
	}
	// In addition to the current draft, retain at most one frame of undo-only
	// payloads. Charge each slot once, even across repeated text edits.
	used := make([]bool, len(t.images))
	var added []int
	remaining := 0
	mark := func(text string) bool {
		added = added[:0]
		for _, match := range imageMarker.FindAllStringSubmatch(text, -1) {
			n, err := strconv.Atoi(match[1])
			if err != nil || n < 1 || n > len(used) || used[n-1] {
				continue
			}
			i := n - 1
			used[i] = true
			added = append(added, i)
			remaining -= len(t.images[i].Data) + len(t.images[i].MimeType)
		}
		return remaining >= 0
	}
	mark(t.editor.Value())
	remaining = limit
	t.editor.TrimUndo(mark)
	if remaining < 0 {
		for _, i := range added {
			used[i] = false
		}
	}
	for i := range t.images {
		if !used[i] {
			t.images[i] = view.Image{}
		}
	}
}

// referencedImages keeps the images text refers to, ordered by first
// reference and renumbered from 1 in both. Unknown markers stay text.
func referencedImages(text string, images []view.Image) (string, []view.Image) {
	var selected []view.Image
	numbers := map[int]int{}
	text = imageMarker.ReplaceAllStringFunc(text, func(marker string) string {
		i, err := strconv.Atoi(marker[6 : len(marker)-1])
		if err != nil || i < 1 || i > len(images) || images[i-1].Data == "" {
			return marker
		}
		n, ok := numbers[i]
		if !ok {
			selected = append(selected, images[i-1])
			n = len(selected)
			numbers[i] = n
		}
		return fmt.Sprintf("[image%d]", n)
	})
	return text, selected
}

// shiftImages renumbers markers that refer to images (1..count) by delta.
func shiftImages(text string, count, delta int) string {
	return imageMarker.ReplaceAllStringFunc(text, func(marker string) string {
		i, err := strconv.Atoi(marker[6 : len(marker)-1])
		if err != nil || i < 1 || i > count {
			return marker
		}
		return fmt.Sprintf("[image%d]", i+delta)
	})
}

// promptTooLarge reports whether a prompt frame would exceed the daemon's
// read limit.
func promptTooLarge(p proto.SubmitParams) bool {
	return promptTooLargeLimit(p, promptFrameLimit)
}

func promptTooLargeLimit(p proto.SubmitParams, limit int) bool {
	raw := len(p.Text)
	for _, img := range p.Images {
		raw += len(img.Data) + len(img.MimeType)
	}
	if raw+promptFrameSlack > limit {
		return true
	}
	if len(p.Images) == 0 && len(p.Text) < (limit-promptFrameSlack)/6 {
		return false
	}
	b, err := json.Marshal(p)
	return err != nil || len(b)+promptFrameSlack > limit
}
