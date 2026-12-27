package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

var (
	imgA = view.Image{Data: "QUFB", MimeType: "image/png"}
	imgB = view.Image{Data: "QkJC", MimeType: "image/jpeg"}
)

// pasteKey is the effective app.clipboard.pasteImage key (Alt+V on WSL).
func pasteKey(m *Model) tea.KeyPressMsg {
	if m.keyLabel("app.clipboard.pasteImage") == "alt+v" {
		return key('v', tea.ModAlt)
	}
	return key('v', tea.ModCtrl)
}

// stubClipboard makes each read return the next result.
func stubClipboard(m *Model, results ...ClipboardContent) {
	m.readClipboard = func(context.Context) (ClipboardContent, error) {
		if len(results) == 0 {
			return ClipboardContent{}, ErrClipboardEmpty
		}
		r := results[0]
		results = results[1:]
		return r, nil
	}
}

func TestPasteTextPreservesLineBreaks(t *testing.T) {
	const input = "one\r\ntwo\r\rthree\nfour\x1b[31m\x07"
	const want = "one\ntwo\n\nthree\nfour"
	for _, source := range []string{"bracketed", "system", "OSC52"} {
		t.Run(source, func(t *testing.T) {
			m, d := modelFixture(t)
			drain(t, m, m.newDraft())
			switch source {
			case "bracketed":
				drain(t, m, m.update(tea.PasteMsg{Content: input}))
			case "system":
				stubClipboard(m, ClipboardContent{Text: input})
				press(t, m, pasteKey(m))
			case "OSC52":
				stubClipboard(m) // Empty system clipboard triggers the terminal fallback.
				press(t, m, pasteKey(m))
				drain(t, m, m.update(tea.ClipboardMsg{Content: input, Selection: 'c'}))
			}
			got := m.cur.editor.Value()
			require.Thatf(t, got == want, "editor value = %q, want %q", got, want)
			noRequest(t, d)
		})
	}
}

func TestNewSessionClipboard(t *testing.T) {
	for _, source := range []string{"native", "OSC52"} {
		for _, action := range []string{"command", "clear", "changed"} {
			t.Run(source+"/"+action, func(t *testing.T) {
				m, d := modelFixture(t)
				typeText(t, m, "private")
				draft := m.cur
				stubClipboard(m, ClipboardContent{Text: "/new"})
				if source == "OSC52" {
					stubClipboard(m)
				}
				read := m.update(pasteKey(m))
				if source == "OSC52" {
					drain(t, m, read)
					read = func() tea.Msg { return tea.ClipboardMsg{Content: "/new", Selection: 'c'} }
				}
				require.That(t, draft.unlisted())
				switch action {
				case "clear":
					press(t, m, key('c', tea.ModCtrl))
				case "changed":
					typeText(t, m, "changed")
				}
				drain(t, m, read)
				want := "private/new"
				switch action {
				case "clear":
					want = ""
				case "changed":
					want += "changed"
				}
				require.That(t, m.cur == draft && draft.unlisted() && draft.editor.Value() == want && draft.pasting == 0, draft.editor.Value())
				noRequest(t, d)
			})
		}
	}
}

func TestPasteImageOnDraftFirstSend(t *testing.T) {
	m, d := modelFixture(t)
	seedDraft(m)
	drain(t, m, m.newDraft())
	stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}}, ClipboardContent{Text: "@\"/tmp/my notes.txt\" "})
	typeText(t, m, "see ")
	press(t, m, pasteKey(m))
	typeText(t, m, " and ")
	press(t, m, pasteKey(m))
	tb := m.cur
	require.Thatf(t, tb.editor.Value() == "see [image1] and @\"/tmp/my notes.txt\" " && len(tb.images) == 1 && tb.session == "", "%q %d", tb.editor.Value(), len(tb.images))
	noRequest(t, d) // pasting starts nothing
	press(t, m, key(tea.KeyEnter))
	create := req(t, d)
	n, err := decode[proto.SessionNewParams](create.Params)
	require.NoError(t, err)
	require.That(t, create.Method == proto.MethodSessionNew && n.RouteID == "fixture", create.Method, n)
	p := firstSubscribedSubmit(t, d)
	require.That(t, p.OperationID != "" && p.RouteID == n.RouteID, p)
	require.Thatf(t, p.Session == "n" && p.Text == "see [image1] and @\"/tmp/my notes.txt\"" && len(p.Images) == 1 && p.Images[0] == imgA, "%+v", p)
	require.That(t, tb.images == nil && tb.editor.Value() == "", "attachments kept after send")
}

func TestPasteUndoRestoresImagePayload(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}}, ClipboardContent{Text: "temp"})
	press(t, m, pasteKey(m))
	tb.editor.Update("tui.editor.deleteToLineStart", tea.KeyPressMsg{})
	require.That(t, tb.editor.Value() == "", tb.editor.Value())
	press(t, m, pasteKey(m))
	require.That(t, tb.editor.Value() == "temp", tb.editor.Value())
	for range 2 {
		tb.editor.Update("tui.editor.undo", tea.KeyPressMsg{})
	}
	require.That(t, tb.editor.Value() == "[image1]", tb.editor.Value())
	press(t, m, key(tea.KeyEnter))
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Text == "[image1]" && len(p.Images) == 1 && p.Images[0] == imgA, p.Text, p.Images)
}

// largeImage fits alone but two copies exceed both the paste and undo budgets.
func largeImage() view.Image {
	const block = "AAAABBBB"
	return view.Image{Data: strings.Repeat(block, promptFrameLimit/2/len(block)+1), MimeType: "image/png"}
}

func TestImageUndoBudget(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	img := largeImage()
	large := ClipboardContent{Images: []view.Image{img}}
	stubClipboard(m, large, large, large)
	for range 2 {
		press(t, m, pasteKey(m))
		tb.editor.Update("tui.editor.deleteToLineStart", tea.KeyPressMsg{})
	}
	press(t, m, pasteKey(m))
	require.That(t, tb.editor.Value() == "[image3]" && len(tb.images) == 3 &&
		tb.images[0].Data == "" && tb.images[1] == img && tb.images[2] == img, "unbounded image undo")
	for range 2 {
		tb.editor.Update("tui.editor.undo", tea.KeyPressMsg{})
	}
	require.That(t, tb.editor.Value() == "[image2]" && tb.images[1] == img, "most recent image lost")
	for range 3 {
		tb.editor.Update("tui.editor.undo", tea.KeyPressMsg{})
		require.That(t, tb.editor.Value() != "[image1]", "undo restored an evicted marker")
	}
}

func TestPastedImagesFollowMarkers(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}}, ClipboardContent{Images: []view.Image{imgB}})
	press(t, m, pasteKey(m), pasteKey(m))
	require.Thatf(t, tb.editor.Value() == "[image1][image2]", "%q", tb.editor.Value())
	// Deleting a marker drops its image; the rest is renumbered.
	tb.editor.SetValue("x [image2] y [image2] [image9]")
	press(t, m, key(tea.KeyEnter))
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.Thatf(t, p.Text == "x [image1] y [image1] [image9]" && len(p.Images) == 1 && p.Images[0] == imgB, "%+v", p)
	// The same key sends image-only follow-ups.
	stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}})
	press(t, m, pasteKey(m), key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.Thatf(t, p.Text == "[image1]" && len(p.Images) == 1 && p.Images[0] == imgA, "%+v", p)
	// Without a marker nothing is attached.
	stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}})
	press(t, m, pasteKey(m))
	tb.editor.SetValue("plain")
	press(t, m, key(tea.KeyEnter))
	p = proto.SubmitParams{}
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.Thatf(t, len(p.Images) == 0 && p.Text == "plain", "%+v", p)
}

func rejectedImagePromptFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{NotDelivered: true, Code: proto.CodeBadRequest, Message: "nope"}
	})
	stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}}, ClipboardContent{Images: []view.Image{imgB}})
	press(t, m, pasteKey(m))
	return m, d, tb
}

func TestPromptFailureOverwritesNewerImages(t *testing.T) {
	m, d, tb := rejectedImagePromptFixture(t)
	typeText(t, m, " old")
	cmd := m.update(key(tea.KeyEnter))
	press(t, m, pasteKey(m))
	typeText(t, m, " new")
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionSubmit, nil)
	require.Thatf(t, tb.editor.Value() == "[image1] old" && len(tb.images) == 1 && tb.images[0] == imgA && len(tb.uncertain) == 0, "%q %v", tb.editor.Value(), tb.images)
	// A disconnect while sending keeps the images as well.
	d.on(proto.MethodSessionSubmit, nil)
	tb.editor.SetValue("[image1] only")
	cmd = m.update(key(tea.KeyEnter))
	cmd() // peer received it, but the client hasn't processed its reply
	expect(t, d, proto.MethodSessionSubmit, nil)
	m.disconnected()
	require.That(t, tb.editor.Value() == "[image1] only" && len(tb.images) == 1 && tb.images[0] == imgA, "lost unacknowledged text or image")
	mustContain(t, m, "送达情况未知", "草稿已恢复")
	require.That(t, !m.canReviewReceipts(tb) && len(tb.uncertain) == 1, "unknown delivery should await reconciliation")
	noRequest(t, d)
}

func TestPromptFailureRestoresOriginalImageOnly(t *testing.T) {
	m, d, tb := rejectedImagePromptFixture(t)
	cmd := m.update(key(tea.KeyEnter))
	// Same marker text, different image, while the prompt is in flight.
	press(t, m, pasteKey(m))
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionSubmit, nil)
	text, sent := referencedImages(tb.editor.Value(), tb.images)
	require.Thatf(t, text == "[image1]" && len(sent) == 1 && sent[0] == imgA, "%q %v", tb.editor.Value(), tb.images)
	// A plain-text draft already back in the editor is not duplicated.
	tb.editor.SetValue("same")
	tb.clearImages()
	tb.restoreInput("same", nil, false)
	require.Thatf(t, tb.editor.Value() == "same", "%q", tb.editor.Value())
}

func TestPasteWaitsAndClearDiscards(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}})
	read := m.update(pasteKey(m))
	typeText(t, m, "hi")
	press(t, m, key(tea.KeyEnter))
	noRequest(t, d)
	require.That(t, tb.editor.Value() == "hi" && strings.Contains(m.toast.text, "剪贴板"), tb.editor.Value(), m.toast)
	// The read lands at the caret of Ctrl+V; the caret stays after newer typing.
	drain(t, m, read)
	require.Thatf(t, tb.editor.Value() == "[image1]hi" && tb.editor.CursorOffset() == len("[image1]hi") && tb.pasting == 0, "%q %d", tb.editor.Value(), tb.editor.CursorOffset())
	// Clearing drops the attachments and a read still in flight.
	read = m.update(pasteKey(m))
	press(t, m, key('c', tea.ModCtrl))
	drain(t, m, read)
	require.Thatf(t, tb.editor.Value() == "" && len(tb.images) == 0 && tb.pasting == 0, "%q %d", tb.editor.Value(), len(tb.images))
}

func TestTerminalClipboardFallbackDraftReuse(t *testing.T) {
	m, d := modelFixture(t)
	draft := m.cur
	stubClipboard(m)
	press(t, m, pasteKey(m))
	require.That(t, m.termPaste != nil && draft.empty())
	history := focusLive(t, m, d, "history")
	require.That(t, history == draft)
	drain(t, m, m.update(tea.ClipboardMsg{Content: "private", Selection: 'c'}))
	require.That(t, history.editor.Value() == "", history.editor.Value())
}

func TestTerminalClipboardFallbackStartupImport(t *testing.T) {
	m, d := modelFixture(t)
	m.opts.File = "/sessions/selected.jsonl"
	info := proto.SessionInfo{Session: "history", LogicalID: "stable", File: m.opts.File, Cwd: m.opts.Cwd, Phase: proto.PhaseCold}
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: info}, nil))
	draft := m.cur
	stubClipboard(m)
	bootstrap := m.bootstrap()
	press(t, m, pasteKey(m))
	require.That(t, m.termPaste != nil && draft.empty())
	drain(t, m, bootstrap)
	require.That(t, m.cur == draft && m.cur.ready && m.cur.session == info.Session)
	drain(t, m, m.update(tea.ClipboardMsg{Content: "private", Selection: 'c'}))
	require.That(t, m.cur.editor.Value() == "", m.cur.editor.Value())
}

func TestTerminalClipboardFallbackTargetsAskingTab(t *testing.T) {
	m, d := modelFixture(t)
	a := focusLive(t, m, d, "a")
	m.readClipboard = func(context.Context) (ClipboardContent, error) { return ClipboardContent{}, ErrClipboardUnavailable }
	typeText(t, m, "x")
	press(t, m, pasteKey(m))
	require.That(t, m.termPaste != nil && a.pasting == 0, "no OSC 52 fallback, or send blocked by it")
	b := focusLive(t, m, d, "b")
	drain(t, m, m.update(tea.ClipboardMsg{Content: "pasted\x1b[31m", Selection: 'c'}))
	require.Thatf(t, a.editor.Value() == "xpasted", "%q", a.editor.Value())
	require.That(t, b.editor.Value() == "", "pasted into the wrong tab")
	// An answer nobody waits for, or a late one, is dropped.
	drain(t, m, m.update(tea.ClipboardMsg{Content: "stray"}))
	press(t, m, pasteKey(m))
	m.termPaste.until = time.Now().Add(-time.Second)
	drain(t, m, m.update(tea.ClipboardMsg{Content: "late"}))
	require.That(t, b.editor.Value() == "" && !strings.Contains(a.editor.Value(), "stray"), a.editor.Value(), b.editor.Value())
}

func TestImagesStayUnderFrameLimit(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	big := largeImage()
	stubClipboard(m, ClipboardContent{Images: []view.Image{big}}, ClipboardContent{Images: []view.Image{big}})
	press(t, m, pasteKey(m), pasteKey(m))
	require.Thatf(t, tb.editor.Value() == "[image1]" && len(tb.images) == 1 && strings.Contains(m.toast.text, "16 MiB"), "%q %d %q", tb.editor.Value(), len(tb.images), m.toast.text)
	// Deleting the big image's marker frees its budget for another image.
	// Shift by one base64 quartet: distinct data, still over half a frame.
	other := view.Image{Data: big.Data[4:], MimeType: big.MimeType}
	tb.editor.SetValue("")
	stubClipboard(m, ClipboardContent{Images: []view.Image{other}})
	press(t, m, pasteKey(m))
	v := tb.editor.Value()
	require.Thatf(t, v == "[image2]" && len(tb.images) == 2 && tb.images[0].Data == "" && tb.images[1] == other, "%q", v)
	text, sent := referencedImages(tb.editor.Value(), tb.images)
	require.Thatf(t, text == "[image1]" && len(sent) == 1 && sent[0] == other, "%q %d", text, len(sent))
	// Markers typed by hand can still exceed the limit: the send is refused.
	tb.images = []view.Image{big, big}
	tb.editor.SetValue("[image1] [image2]")
	press(t, m, key(tea.KeyEnter))
	noRequest(t, d)
	require.That(t, tb.editor.Value() == "[image1] [image2]" && len(tb.images) == 2 && tb.images[0] == big && tb.images[1] == big && !tb.sending, "oversized draft not kept")
	require.That(t, strings.Contains(m.toast.text, "16 MiB") && strings.Contains(m.toast.text, "[imageN]"), m.toast.text)
}

func TestTextOnlyPromptTooLargeAndClearedImageSlots(t *testing.T) {
	// Text-only prompt exceeding 16 MiB must be rejected by promptTooLarge and send().
	require.That(t, !promptTooLarge(proto.SubmitParams{Session: "a", Text: "short"}))
	// encoding/json escapes each '<' as six bytes (\u003c), so the encoded
	// text alone exceeds the limit with a sixth as many editor runes.
	huge := strings.Repeat("<", promptFrameLimit/6+1)
	require.That(t, promptTooLarge(proto.SubmitParams{Session: "a", Text: huge}), "text-only 16 MiB prompt bypassed frame limit")

	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.editor.SetValue(huge)
	drain(t, m, m.send())
	noQueuedRequest(t, d)
	require.That(t, !tb.sending && tb.editor.Value() == huge && strings.Contains(m.toast.text, "16 MiB") && !strings.Contains(m.toast.text, "[imageN]"), m.toast.text)

	// Deleting [image1] and pasting another image frees slot 0 without renumbering [image2].
	tb.editor.SetValue("")
	stubClipboard(m, ClipboardContent{Images: []view.Image{imgA}}, ClipboardContent{Images: []view.Image{imgB}})
	press(t, m, pasteKey(m))
	require.That(t, tb.editor.Value() == "[image1]" && len(tb.images) == 1 && tb.images[0] == imgA)
	tb.editor.SetValue("")
	press(t, m, pasteKey(m))
	require.That(t, tb.editor.Value() == "[image2]" && len(tb.images) == 2 && tb.images[0].Data == "" && tb.images[1] == imgB, tb.images)
	text, sent := referencedImages("[image1] [image2]", tb.images)
	require.That(t, text == "[image1] [image1]" && len(sent) == 1 && sent[0] == imgB, text, sent)
}
