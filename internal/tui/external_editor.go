package tui

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/render"
)

type draftEdited struct {
	tab           *tab
	before, after string
	err           error
}

func (m *Model) editExternal(t *tab) tea.Cmd {
	before := t.editor.Value()
	f, err := os.CreateTemp("", "mogu-draft-*.md")
	if err != nil {
		m.editorError(err)
		return nil
	}
	path := f.Name()
	_, err = f.WriteString(before + "\n") // one file terminator outside the draft
	err = errors.Join(err, f.Close())
	var argv []string
	if err == nil {
		argv, err = m.target.env().editorArgv(path)
	}
	if err != nil {
		m.editorError(errors.Join(err, os.Remove(path)))
		return nil
	}
	return m.runEditor(exec.Command(argv[0], argv[1:]...), func(err error) tea.Msg {
		v := draftEdited{tab: t, before: before}
		if err == nil {
			var data []byte
			data, err = os.ReadFile(path)
			if err == nil && !utf8.Valid(data) {
				err = errors.New("invalid UTF-8")
			}
			if string(data) == before+"\n" {
				v.after = before
			} else {
				v.after = render.Clean(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"))
			}
		}
		v.err = errors.Join(err, os.Remove(path))
		return v
	})
}

func (m *Model) editorError(err error) {
	m.fail(m.tr("External editor: ", "外部编辑器：") + err.Error())
}

func (m *Model) finishDraftEdit(v draftEdited) tea.Cmd {
	m.pointerShape = ""
	t := v.tab
	if m.byID(t.id) != t {
		return nil
	}
	if v.err != nil {
		m.editorError(v.err)
		return nil
	}
	if v.before == v.after {
		return nil
	}
	if t.editor.Value() != v.before {
		return m.fail(m.tr("Draft changed; external edit discarded", "草稿已更改；未应用外部编辑"))
	}
	t.editor.ReplaceDraft(render.Clean(v.after))
	t.clearHandoffIfEmpty()
	t.recall = -1
	return m.updateCompletion(t)
}
