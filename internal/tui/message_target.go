package tui

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Files and links in messages. Ported from pi-goui
// internal/core/ui/message_target_open.go (MIT, Copyright (c) 2026 cavaldos).
//
// The renderer marks targets as inert data (render.Document.MessageTargetAt).
// A completed click (press and release without moving) on one either copies
// it or, in the default "open" mode, opens it on the machine running mogu:
// http(s) links in the browser, regular local files in the user's editor.
// Nothing touches the disk or starts a program while drawing or hovering;
// the click resolves the target in a command, off the update loop. Paths are
// the daemon's: with a remote daemon a path that does not exist here is
// copied instead. Programs are started directly, never through a shell, and
// files are passed as absolute paths so they cannot be read as options.

// targetLauncher is the open state: the newest click (older answers are
// dropped) and seams that tests replace. Nil fields mean the real system.
type targetLauncher struct {
	seq uint64

	getenv   func(string) string
	lookPath func(string) (string, error)
	stat     func(string) (fs.FileInfo, error)
	goos     string
	exec     func(*exec.Cmd, tea.ExecCallback) tea.Cmd // the editor
	run      func(*exec.Cmd) error                     // the browser
}

// targetEnv is the copy a resolving command works with.
type targetEnv struct {
	getenv   func(string) string
	lookPath func(string) (string, error)
	stat     func(string) (fs.FileInfo, error)
	goos     string
}

func (l *targetLauncher) env() targetEnv {
	e := targetEnv{getenv: l.getenv, lookPath: l.lookPath, stat: l.stat, goos: l.goos}
	if e.getenv == nil {
		e.getenv = os.Getenv
	}
	if e.lookPath == nil {
		e.lookPath = exec.LookPath
	}
	if e.stat == nil {
		e.stat = os.Stat
	}
	e.goos = cmp.Or(e.goos, runtime.GOOS)
	return e
}

// targetResolved answers one click: a program to start, a missing file, or
// why the target cannot be opened.
type targetResolved struct {
	seq     uint64
	raw     string
	argv    []string // absolute program path first
	editor  bool
	missing bool
	err     error
}

// targetDone reports a launched program's end.
type targetDone struct {
	editor bool
	err    error
}

var (
	errTargetMissing = errors.New("no such file on this computer")
	fileLocation     = regexp.MustCompile(`:[0-9]+(?::[0-9]+)?$`)
)

// resolveTarget accepts http(s) links with a host and regular files. A
// relative path is joined to the session's directory; a :line[:column]
// suffix is dropped when only the bare file exists.
func (e targetEnv) resolveTarget(cwd, raw string) (dest string, file bool, err error) {
	if raw == "" || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", false, errors.New("not a link or file")
	}
	if strings.Contains(raw, "://") {
		u, perr := url.Parse(raw)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.ContainsFunc(raw, unicode.IsSpace) {
			return "", false, errors.New("only http and https links open")
		}
		return u.String(), false, nil
	}
	if strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, `\\`) {
		return "", false, errors.New("network paths are not opened")
	}
	path := raw
	if !filepath.IsAbs(path) {
		if !filepath.IsAbs(cwd) {
			return "", false, errTargetMissing
		}
		path = filepath.Join(cwd, path)
	}
	path = filepath.Clean(path)
	for _, p := range []string{path, fileLocation.ReplaceAllString(path, "")} {
		info, serr := e.stat(p)
		if serr != nil {
			continue
		}
		if !info.Mode().IsRegular() {
			return "", false, errors.New("not a regular file")
		}
		return p, true, nil
	}
	return "", false, errTargetMissing
}

// browserArgv opens a link with the platform's URL opener.
func (e targetEnv) browserArgv(link string) ([]string, error) {
	var name string
	switch e.goos {
	case "linux", "freebsd", "openbsd", "netbsd", "dragonfly":
		name = "xdg-open"
	case "darwin":
		name = "open"
	default:
		return nil, fmt.Errorf("opening links is not supported on %s", e.goos)
	}
	bin, err := e.lookPath(name)
	if err != nil {
		return nil, fmt.Errorf("%s not found", name)
	}
	return []string{bin, link}, nil
}

// editorArgv opens a file in $EDITOR, else $VISUAL, else vi. The variable may
// name a program (even one with spaces in its path) or a simple command line;
// quotes group words, and nothing is expanded. The system file opener is
// never used: it could run the file.
func (e targetEnv) editorArgv(path string) ([]string, error) {
	for _, key := range []string{"EDITOR", "VISUAL"} {
		value := strings.TrimSpace(e.getenv(key))
		if value == "" {
			continue
		}
		if bin, err := e.lookPath(value); err == nil {
			return []string{bin, path}, nil
		}
		args, err := splitCommand(value)
		if err != nil {
			return nil, fmt.Errorf("$%s: %w", key, err)
		}
		if len(args) == 0 {
			continue
		}
		bin, err := e.lookPath(args[0])
		if err != nil {
			return nil, fmt.Errorf("$%s: %s not found", key, args[0])
		}
		return append(append([]string{bin}, args[1:]...), path), nil
	}
	if bin, err := e.lookPath("vi"); err == nil {
		return []string{bin, path}, nil
	}
	return nil, errors.New("set EDITOR or VISUAL to open files")
}

// splitCommand splits words on blanks. Single quotes keep text as is, double
// quotes and a backslash escape the next character; there is no expansion.
func splitCommand(s string) ([]string, error) {
	var args []string
	var word strings.Builder
	inWord, quote, escaped := false, rune(0), false
	for _, r := range s {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped = false
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\\':
			escaped, inWord = true, true
		case quote == '"':
			if r == '"' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case unicode.IsSpace(r):
			if inWord {
				args = append(args, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("unterminated quote or escape")
	}
	if inWord {
		args = append(args, word.String())
	}
	return args, nil
}

func (e targetEnv) resolve(seq uint64, cwd, raw string) targetResolved {
	r := targetResolved{seq: seq, raw: raw}
	dest, file, err := e.resolveTarget(cwd, raw)
	switch {
	case errors.Is(err, errTargetMissing):
		r.missing = true
	case err != nil:
		r.err = err
	case file:
		r.editor = true
		r.argv, r.err = e.editorArgv(dest)
	default:
		r.argv, r.err = e.browserArgv(dest)
	}
	return r
}

// clickTarget handles a completed click, never a drag selection.
func (m *Model) clickTarget(action render.MessageAction, cwd string) tea.Cmd {
	if m.top() != nil || m.form != nil || m.picker != nil {
		return nil
	}
	if action.CopyOnly || m.opts.LinkClick == config.LinkClickCopy {
		return m.copyText(action.Text)
	}
	l := &m.target
	l.seq++
	seq, env := l.seq, l.env()
	return func() tea.Msg { return env.resolve(seq, cwd, action.Text) }
}

func (m *Model) targetResolved(v targetResolved) tea.Cmd {
	if v.seq != m.target.seq || m.quitting {
		return nil // a newer click, or the program is ending
	}
	switch {
	case v.missing:
		m.warn(m.tr("Not a file on this computer; copied: ", "本机没有此文件，已复制：") + v.raw)
		return tea.SetClipboard(v.raw)
	case v.err != nil:
		return m.fail(m.tr("Cannot open: ", "无法打开：") + v.err.Error())
	}
	cmd := exec.Command(v.argv[0], v.argv[1:]...)
	if !v.editor {
		run := m.target.run
		if run == nil {
			run = (*exec.Cmd).Run
		}
		m.notice(m.tr("Opening in the browser", "正在用浏览器打开"))
		return func() tea.Msg { return targetDone{err: run(cmd)} }
	}
	// The editor takes the terminal: no selection or hand pointer is left
	// behind, and the shape is sent again once the TUI is back.
	m.sel = mouseSelection{}
	return m.runEditor(cmd, func(err error) tea.Msg { return targetDone{editor: true, err: err} })
}

func (m *Model) runEditor(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
	start := m.target.exec
	if start == nil {
		start = tea.ExecProcess
	}
	open := start(cmd, done)
	if m.pointerShape == "" || m.pointerShape == pointerDefault {
		return open
	}
	m.pointerShape = pointerDefault
	return tea.Sequence(tea.Raw(ansi.SetPointerShape(pointerDefault)), open)
}

func (m *Model) targetDone(v targetDone) {
	if v.editor {
		m.pointerShape = "" // the terminal may have reset it
	}
	if v.err == nil {
		return
	}
	if v.editor {
		m.fail(m.tr("Editor: ", "编辑器：") + v.err.Error())
	} else {
		m.fail(m.tr("Browser: ", "浏览器：") + v.err.Error())
	}
}

// transcriptTargetAt is the action under a screen cell of the
// conversation.
func (m *Model) transcriptTargetAt(x, y int) (render.MessageAction, bool) {
	col, row, ok := m.transcriptCell(x, y, false)
	if !ok {
		return render.MessageAction{}, false
	}
	return m.cur.doc.MessageTargetAt(row, col)
}

// overlayCopy brightens the code copy button under the pointer; rows start
// at the main body's top.
func (m *Model) overlayCopy(rows []string) {
	if !m.side.pointerKnown {
		return
	}
	col, row, ok := m.transcriptCell(m.side.pointerX, m.side.pointerY, true)
	if !ok {
		return
	}
	if a, ok := m.cur.doc.MessageTargetAt(row, col); ok && a.CopyOnly {
		if i := m.side.pointerY - m.lay.bodyTop; i >= 0 && i < len(rows) {
			rows[i] = render.HoverCopy(rows[i], a.Start, a.End, m.opts.Theme)
		}
	}
}

// paneTargetAt is the action under a screen cell of a Worker task's
// conversation. Tool details carry no targets.
func (m *Model) paneTargetAt(x, y int) (render.MessageAction, bool) {
	col, row, ok := m.paneDocCell(x, y)
	if !ok {
		return render.MessageAction{}, false
	}
	return m.inspector.worker.doc.MessageTargetAt(row, col)
}
