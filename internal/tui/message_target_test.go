package tui

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// fakeFS stats only the listed paths: true for a regular file, false for a
// directory.
func fakeFS(files map[string]bool) func(string) (fs.FileInfo, error) {
	return func(p string) (fs.FileInfo, error) {
		regular, ok := files[p]
		if !ok {
			return nil, fs.ErrNotExist
		}
		if regular {
			return os.Stat(os.Args[0]) // any regular file
		}
		return os.Stat(os.TempDir())
	}
}

func TestResolveMessageTarget(t *testing.T) {
	e := targetEnv{stat: fakeFS(map[string]bool{"/p/a.go": true, "/p/dir": false, "/abs/x.md": true})}
	for _, tc := range []struct {
		cwd, raw, dest string
		file           bool
		err            string // "missing" for errTargetMissing
	}{
		{"/p", "https://example.com/a?b=1", "https://example.com/a?b=1", false, ""},
		{"/p", "http://example.com", "http://example.com", false, ""},
		{"/p", "ftp://example.com/a", "", false, "only http"},
		{"/p", "https:///nohost", "", false, "only http"},
		{"/p", "javascript://x%0aalert(1)", "", false, "only http"},
		{"/p", "a.go", "/p/a.go", true, ""},
		{"/p", "./a.go:12:3", "/p/a.go", true, ""},
		{"/p", "a.go:7", "/p/a.go", true, ""},
		{"/x", "/abs/x.md", "/abs/x.md", true, ""},
		{"/p", "dir", "", false, "not a regular file"},
		{"/p", "missing.go", "", false, "missing"},
		{"", "a.go", "", false, "missing"},
		{"relative", "a.go", "", false, "missing"},
		{"/p", "//server/share/a.go", "", false, "network"},
		{"/p", `\\server\share`, "", false, "network"},
		{"/p", "a\x1b.go", "", false, "not a link"},
		{"/p", "", "", false, "not a link"},
	} {
		dest, file, err := e.resolveTarget(tc.cwd, tc.raw)
		switch {
		case tc.err == "missing":
			if !errors.Is(err, errTargetMissing) {
				t.Errorf("%q: want missing, got %v", tc.raw, err)
			}
		case tc.err != "":
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q: want %q, got %v", tc.raw, tc.err, err)
			}
		case err != nil || dest != tc.dest || file != tc.file:
			t.Errorf("%q: got %q %v %v", tc.raw, dest, file, err)
		}
	}
}

func TestEditorAndBrowserCommands(t *testing.T) {
	bins := map[string]string{"nvim": "/bin/nvim", "code": "/opt/code", "vi": "/bin/vi", "/Apps/My Editor": "/Apps/My Editor", "xdg-open": "/bin/xdg-open", "open": "/usr/bin/open"}
	look := func(name string) (string, error) {
		if p, ok := bins[name]; ok {
			return p, nil
		}
		return "", exec.ErrNotFound
	}
	for _, tc := range []struct {
		editor, visual string
		want           []string
		err            string
	}{
		{"nvim", "", []string{"/bin/nvim", "/f"}, ""},
		{"code --wait -n", "", []string{"/opt/code", "--wait", "-n", "/f"}, ""},
		{`code '--user-data-dir=/a b' "x\"y" $HOME`, "", []string{"/opt/code", "--user-data-dir=/a b", `x"y`, "$HOME", "/f"}, ""},
		{"/Apps/My Editor", "", []string{"/Apps/My Editor", "/f"}, ""},
		{"", "code -w", []string{"/opt/code", "-w", "/f"}, ""},
		{"nvim", "code", []string{"/bin/nvim", "/f"}, ""}, // EDITOR wins
		{"", "", []string{"/bin/vi", "/f"}, ""},
		{"code 'open", "", nil, "unterminated"},
		{"nope -x", "", nil, "nope not found"},
	} {
		e := targetEnv{lookPath: look, getenv: func(k string) string {
			return map[string]string{"EDITOR": tc.editor, "VISUAL": tc.visual}[k]
		}}
		got, err := e.editorArgv("/f")
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q: want error %q, got %v %v", tc.editor, tc.err, got, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q/%q: got %q %v", tc.editor, tc.visual, got, err)
		}
	}
	none := targetEnv{lookPath: func(string) (string, error) { return "", exec.ErrNotFound }, getenv: func(string) string { return "" }}
	if _, err := none.editorArgv("/f"); err == nil || !strings.Contains(err.Error(), "EDITOR") {
		t.Fatalf("no editor: %v", err)
	}
	for goos, want := range map[string][]string{"linux": {"/bin/xdg-open", "https://e.x"}, "freebsd": {"/bin/xdg-open", "https://e.x"}, "darwin": {"/usr/bin/open", "https://e.x"}} {
		if got, err := (targetEnv{goos: goos, lookPath: look}).browserArgv("https://e.x"); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q %v", goos, got, err)
		}
	}
	if _, err := (targetEnv{goos: "windows", lookPath: look}).browserArgv("https://e.x"); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("windows: %v", err)
	}
	if _, err := (targetEnv{goos: "linux", lookPath: func(string) (string, error) { return "", exec.ErrNotFound }}).browserArgv("https://e.x"); err == nil {
		t.Fatal("missing xdg-open accepted")
	}
}

// settle runs cmd like Bubble Tea: every message goes back into the model.
// It returns the clipboard writes and the raw terminal writes.
func settle(t *testing.T, m *Model, cmd tea.Cmd) (clips, raws []string) {
	t.Helper()
	var walk func(tea.Cmd, int)
	walk = func(c tea.Cmd, depth int) {
		if c == nil {
			return
		}
		require.That(t, depth <= 20, "command loop")
		msg := c()
		switch v := msg.(type) {
		case nil:
		case tea.BatchMsg:
			for _, x := range v {
				walk(x, depth+1)
			}
		default:
			r := reflect.ValueOf(v)
			switch reflect.TypeOf(v).Name() {
			case "setClipboardMsg":
				clips = append(clips, r.String())
			case "RawMsg":
				raws = append(raws, strings.TrimSpace(r.FieldByName("Msg").Interface().(string)))
			case "sequenceMsg":
				for i := range r.Len() {
					walk(r.Index(i).Interface().(tea.Cmd), depth+1)
				}
			default:
				walk(m.update(v), depth+1)
			}
		}
	}
	walk(cmd, 0)
	return clips, raws
}

const targetURL = "https://example.com/docs?a=1"

const targetText = "See [the docs](" + targetURL + ") and notes/plan.md or gone.md now"

// targetFixture is a conversation with a link and two paths, the session
// directory holding notes/plan.md, and fake opener and editor programs.
func targetFixture(t *testing.T) (m *Model, tb *tab, project, browser string, check func(string)) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh for the fake programs")
	}
	project, bin := t.TempDir(), t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(project, "notes"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(project, "notes", "plan.md"), []byte("plan"), 0o644))
	// Both programs finish in settle. Append argc and argv so duplicates and
	// empty arguments remain visible even after subsequent clicks.
	log := filepath.Join(bin, "launches")
	require.NoError(t, os.WriteFile(log, nil, 0o600))
	const script = `#!/bin/sh
printf '%s\000' "${0##*/}" "$#" "$@" >> "${0%/*}/launches"
`
	for _, name := range []string{"xdg-open", "open", "fake editor"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755))
	}
	editor := filepath.Join(bin, "fake editor")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EDITOR", "'"+editor+"' --wait")
	m, tb = inspectorFixture(t, 120, 30, false,
		view.Item{ID: "u", Role: "user", Text: "question"},
		view.Item{ID: "a", Role: "assistant", Text: targetText})
	tb.cwd = project
	opener := map[string]string{"linux": "xdg-open", "darwin": "open"}[runtime.GOOS]
	if opener == "" {
		t.Skip("no URL opener on " + runtime.GOOS)
	}
	// Run the editor here instead of handing it the terminal.
	m.target.exec = func(cmd *exec.Cmd, cb tea.ExecCallback) tea.Cmd {
		return func() tea.Msg { return cb(cmd.Run()) }
	}
	screen(m)
	return m, tb, project, strings.Join([]string{opener, "1", targetURL, ""}, "\x00"), func(want string) {
		t.Helper()
		data, err := os.ReadFile(log)
		require.NoError(t, err)
		require.Thatf(t, string(data) == want, "launches %q, want %q", data, want)
	}
}

func TestCodeFoldClick(t *testing.T) {
	code := strings.Repeat("preview\n", 17) + "eighteenth\n" + strings.Repeat("extra line\n", 40) + "tail"
	m, tb := inspectorFixture(t, 110, 34, false, view.Item{ID: "a", Role: "assistant", Text: "```go\n" + code + "\n```\n\nafter"})
	plain := screen(m)
	require.Thatf(t, strings.Contains(plain, "eighteenth") && !strings.Contains(plain, "extra line") && strings.Contains(plain, "after"), "unexpected preview: %s", plain)
	x, y := cellOf(t, m, m.tr("Copy", "复制"))
	pressAt(m, x, y)
	got, ok := clipboard(t, releaseAt(m, x, y))
	require.That(t, ok && got == code, "folded copy lost code")
	tb.follow = true
	header := y
	show := m.tr("Show 41 more lines", "展开剩余 41行")
	x, y = cellOf(t, m, show)
	require.That(t, y == header+19, "expected the footer after eighteen rows")
	pressAt(m, x, y)
	releaseAt(m, x, y)
	plain = screen(m)
	require.Thatf(t, strings.Contains(plain, m.tr("Collapse", "收起")) && strings.Contains(plain, "extra line") && strings.Contains(tb.doc.FullText(), "tail"), "expansion lost the code header: %s", plain)
	x, y = cellOf(t, m, m.tr("Collapse", "收起"))
	require.That(t, y == header, "expansion moved the header")
	pressAt(m, x, y)
	releaseAt(m, x, y)
	plain = screen(m)
	require.That(t, strings.Contains(plain, show) && !strings.Contains(plain, "extra line") && strings.Contains(plain, "after"), "code did not collapse")

	x, y = cellOf(t, m, show)
	pressAt(m, x, y)
	releaseAt(m, x, y)
	screen(m)
	m.scroll(100)
	plain = screen(m)
	require.That(t, !strings.Contains(plain, "eighteenth") && strings.Contains(plain, "tail"), "did not reach the last code row")
	x, y = cellOf(t, m, m.tr("Collapse", "收起"))
	pressAt(m, x, y)
	releaseAt(m, x, y)
	plain = screen(m)
	require.Thatf(t, strings.Contains(plain, show) && strings.Contains(plain, "eighteenth") && strings.Contains(plain, "after") && !strings.Contains(plain, "tail"), "lost preview on collapse from footer: %s", plain)
}

func TestCodeButtonCopiesSourceOnRelease(t *testing.T) {
	const code = "\tline one  \n\nline two\nhttps://example.com"
	m, _ := inspectorFixture(t, 100, 30, false, view.Item{ID: "a", Role: "assistant", Text: "~~~text\n" + code + "\n~~~"})
	m.opts.LinkClick = config.LinkClickOpen
	screen(m)
	x, y := cellOf(t, m, m.tr("Copy", "复制"))
	button := m.tr("Copy", "复制")
	th := m.opts.Theme
	require.That(t, strings.Contains(m.View().Content, paint(button, th.Muted)), "copy button is not dim")
	move(m, x+2, y)
	require.That(t, strings.Contains(m.View().Content, paint(button, th.Text)), "hovered copy button is not normal")
	move(m, x-2, y)
	require.That(t, !strings.Contains(m.View().Content, paint(button, th.Text)), "copy button stays bright after leaving")
	require.That(t, m.pointerShapeAt(x+2, y) == pointerHand, "no hand over code button")
	require.That(t, pressAt(m, x+2, y) == nil, "press copied before release")
	got, ok := clipboard(t, releaseAt(m, x+2, y))
	require.Thatf(t, ok && got == code, "copied %q, want %q", got, code)
}

func TestClickOpensLinksAndFiles(t *testing.T) {
	m, tb, project, browser, check := targetFixture(t)
	x, y := cellOf(t, m, "the docs")
	require.That(t, m.pointerShapeAt(x+2, y) == pointerHand, "no hand over the link")
	require.That(t, pressAt(m, x+2, y) == nil, "a press acted at once")
	clips, _ := settle(t, m, releaseAt(m, x+2, y))
	require.Thatf(t, len(clips) == 0, "link: clips %q", clips)
	check(browser)
	// A file opens in $EDITOR with its arguments, as an absolute path; the
	// hand pointer is reset first and sent again afterwards.
	fx, fy := cellOf(t, m, "notes/plan.md")
	m.Update(tea.MouseMotionMsg{X: fx, Y: fy}) // sends the hand (OSC 22)
	require.Thatf(t, m.pointerShape == pointerHand, "pointer %q over a file", m.pointerShape)
	require.That(t, pressAt(m, fx+3, fy) == nil, "file opened on press")
	clips, raws := settle(t, m, releaseAt(m, fx+3, fy))
	require.Thatf(t, len(clips) == 0, "editor: clips %q", clips)
	want := browser + strings.Join([]string{"fake editor", "2", "--wait", filepath.Join(project, "notes", "plan.md"), ""}, "\x00")
	check(want)
	require.Thatf(t, len(raws) == 1 && strings.Contains(raws[0], "default") && m.pointerShape == "", "pointer not reset around the editor: %q / %q", raws, m.pointerShape)
	require.That(t, tb.editor.Value() == "" && !m.sel.active(), "opening changed the draft or kept a selection")
	// A path that does not exist here is copied, with a notice.
	gx, gy := cellOf(t, m, "gone.md")
	require.That(t, pressAt(m, gx+1, gy) == nil, "missing file acted on press")
	clips, _ = settle(t, m, releaseAt(m, gx+1, gy))
	require.Thatf(t, reflect.DeepEqual(clips, []string{"gone.md"}), "missing file: clips %q", clips)
	mustContain(t, m, "本机没有此文件")
	// A drag across a link copies the selection and opens nothing.
	settle(t, m, pressAt(m, x, y))
	settle(t, m, dragAt(m, x+8, y))
	clips, _ = settle(t, m, releaseAt(m, x+8, y))
	require.Thatf(t, reflect.DeepEqual(clips, []string{"the docs"}), "drag over a link copied %q", clips)
	// Shift is the terminal's own selection; a popup takes the click.
	settle(t, m, m.update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x + 2, Y: y, Mod: tea.ModShift}))
	settle(t, m, releaseAt(m, x+2, y))
	check(want)
}

func TestLateTargetAnswerIsDropped(t *testing.T) {
	m, _, _, browser, check := targetFixture(t)
	x, y := cellOf(t, m, "the docs")
	pressAt(m, x+2, y)
	first := releaseAt(m, x+2, y)
	pressAt(m, x+2, y)
	second := releaseAt(m, x+2, y)
	cmd := m.update(first())
	require.That(t, cmd == nil, "an older click was acted on")
	settle(t, m, second)
	check(browser)
}

func TestCopyModeAndSetting(t *testing.T) {
	t.Setenv("MOGU_STATE_DIR", t.TempDir())
	m, _, _, _, check := targetFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("MOGU_STATE_DIR"), "tui.json"), []byte(`{"theme":"x"}`), 0o600))
	drain(t, m, m.openSettings(""))
	p := m.findPopup("setting")
	p.selectValue("links")
	mustContain(t, m, "点击文件和链接", "打开（浏览器 / $EDITOR）")
	drain(t, m, m.update(key(tea.KeyEnter)))
	require.Thatf(t, m.opts.LinkClick == config.LinkClickCopy, "mode %q", m.opts.LinkClick)
	mustContain(t, m, "复制到剪贴板")
	if mode, err := config.ReadPreferences().LinkClick(); err != nil || mode != config.LinkClickCopy {
		t.Fatalf("saved %q %v", mode, err)
	}
	data, _ := os.ReadFile(filepath.Join(os.Getenv("MOGU_STATE_DIR"), "tui.json"))
	require.Thatf(t, strings.Contains(string(data), `"theme": "x"`), "other preferences lost: %s", data)
	m.update(key(tea.KeyEscape))
	for _, c := range []struct{ text, want string }{{"the docs", targetURL}, {"notes/plan.md", "notes/plan.md"}} {
		x, y := cellOf(t, m, c.text)
		settle(t, m, pressAt(m, x+1, y))
		clips, _ := settle(t, m, releaseAt(m, x+1, y))
		require.Thatf(t, reflect.DeepEqual(clips, []string{c.want}), "%s copied %q", c.text, clips)
	}
	check("")
	// Switching back opens again.
	drain(t, m, m.openSettings("links"))
	drain(t, m, m.update(key(tea.KeyEnter)))
	if mode, _ := config.ReadPreferences().LinkClick(); mode != config.LinkClickOpen || m.opts.LinkClick != config.LinkClickOpen {
		t.Fatalf("switch back: %q", mode)
	}
}
