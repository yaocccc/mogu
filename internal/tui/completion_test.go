package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/filematch"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// onFiles answers fs.files with reply(params).
func onFiles(t *testing.T, d *fakeDaemon, reply func(proto.FSFilesParams) proto.FSFilesResult) {
	d.on(proto.MethodFSFiles, func(f proto.Frame) (any, *proto.Error) {
		var p proto.FSFilesParams
		require.NoError(t, json.Unmarshal(f.Params, &p))
		return reply(p), nil
	})
}

func focusCommands(t *testing.T, m *Model, d *fakeDaemon, id string) *tab {
	t.Helper()
	s := snapshot(id)
	s.Meta.LogicalID, s.Meta.Actions.Commands = id, true
	d.on(proto.MethodSessionSubscribe, fixedReply(s, nil))
	return focusLive(t, m, d, id)
}

func TestSlashCompletionAndDispatch(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionCommands, func(proto.Frame) (any, *proto.Error) {
		return proto.CommandsResult{Commands: []proto.Command{{Name: "review", Description: "Review code", Source: "prompt"}}}, nil
	})
	tb := focusCommands(t, m, d, "a") // loads session.commands once live
	typeText(t, m, "/rev")
	mustContain(t, m, "/review", "[prompt] Review code")
	typeText(t, m, "x")
	require.That(t, !tb.comp.visible(), "no match should hide completion")
	press(t, m, key(tea.KeyBackspace), key(tea.KeyBackspace), key(tea.KeyBackspace), key(tea.KeyBackspace))
	typeText(t, m, "mo")
	mustContain(t, m, "/model")
	press(t, m, key(tea.KeyTab))
	require.Thatf(t, tb.editor.Value() == "/model ", "%q", tb.editor.Value())
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionModels, nil)
	require.That(t, tb.footer.pinned, "/model did not open the model panel")
	press(t, m, key(tea.KeyEscape)) // the panel takes Enter while open
	// Unknown slash text goes to Pi verbatim.
	typeText(t, m, "/review src please")
	press(t, m, key(tea.KeyEnter))
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Text == "/review src please", p)
	// Esc dismisses until the text changes.
	typeText(t, m, "/he")
	press(t, m, key(tea.KeyEscape))
	require.That(t, !tb.comp.visible(), "escape did not dismiss")
}

func TestCommandsNotRequestedForColdSession(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		s := snapshot("a")
		s.Meta.Phase = proto.PhaseCold
		return s, nil
	})
	focusLive(t, m, d, "a")
	typeText(t, m, "/")
	noRequest(t, d)
	mustContain(t, m, "/new", "/resume")
}

func TestFileCompletionDropsStaleResponses(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	for _, r := range "see @ma" { // no drain: debounce timers stay pending
		m.update(key(r))
	}
	v1 := tb.comp.version
	m.update(key('i'))
	v2 := tb.comp.version
	require.That(t, v1 != v2 && tb.comp.kind == '@' && tb.comp.query == "mai", tb.comp)
	stale := client.Message{Tag: request{method: proto.MethodFSFiles, session: "a", version: v1}, Frame: proto.Frame{Result: raw(proto.FSFilesResult{Files: []string{"STALE.go"}})}}
	m.receive(stale)
	require.That(t, len(tb.comp.items) == 0, "stale response applied")
	// The debounce timer for the superseded version sends nothing.
	require.That(t, m.queryFiles(fileQuery{gen: m.generation, tab: tb.id, session: "a", version: v1, query: "ma"}) == nil, "superseded query sent")
	drain(t, m, m.queryFiles(fileQuery{gen: m.generation, tab: tb.id, session: "a", version: v2, query: "mai"}))
	var q proto.FSFilesParams
	expect(t, d, proto.MethodFSFiles, &q)
	require.That(t, q.Query == "mai" && q.Session == "a", q)
	m.receive(client.Message{Tag: request{method: proto.MethodFSFiles, session: "a", version: v2}, Frame: proto.Frame{Result: raw(proto.FSFilesResult{Files: []string{"src/main.go", "my dir/"}})}})
	mustContain(t, m, "src/main.go", "my dir/")
	press(t, m, key(tea.KeyTab))
	require.Thatf(t, tb.editor.Value() == "see @src/main.go ", "%q", tb.editor.Value())
}

func TestDraftFileCompletionQueriesCwd(t *testing.T) {
	m, d := modelFixture(t)
	drain(t, m, m.newDraft())
	drain(t, m, m.ensureHeaderGit())
	tb := m.cur
	tb.cwd = "/work/proj"
	for _, r := range "see @ma" {
		m.update(key(r))
	}
	require.That(t, tb.session == "" && tb.comp.kind == '@', tb.session, tb.comp)
	drain(t, m, m.queryFiles(fileQuery{gen: m.generation, tab: tb.id, cwd: tb.cwd, version: tb.comp.version, query: "ma"}))
	var q proto.FSFilesParams
	expect(t, d, proto.MethodFSFiles, &q)
	require.That(t, q.Session == "" && q.Cwd == "/work/proj" && q.Query == "ma", q)
	noRequest(t, d) // no session.new just for completion
	m.receive(client.Message{Tag: request{method: proto.MethodFSFiles, tab: tb.id, version: tb.comp.version}, Frame: proto.Frame{Result: raw(proto.FSFilesResult{Files: []string{"main.go"}})}})
	press(t, m, key(tea.KeyTab))
	require.Thatf(t, tb.editor.Value() == "see @main.go ", "%q", tb.editor.Value())
}

func TestFileCompletionNarrowsCachedResults(t *testing.T) {
	m, d := modelFixture(t)
	var queries []string
	files := []string{"aa.go", "ab.go", "AC.go", "ade/", "src/xb.go"}
	onFiles(t, d, func(p proto.FSFilesParams) proto.FSFilesResult {
		queries = append(queries, p.Query)
		if p.Query == "big" {
			return proto.FSFilesResult{Files: make([]string, fileLimit)}
		}
		return proto.FSFilesResult{Files: filematch.Rank(files, p.Query)}
	})
	tb := focusLive(t, m, d, "a")
	typeText(t, m, "see @a") // "@" asks once; "a" narrows that answer
	require.That(t, len(queries) == 1 && len(tb.comp.items) == 4, queries, tb.comp.items)
	// Rank by the requested mode even without a response flag.
	require.That(t, tb.comp.items[0].label == "ade/", tb.comp.items)
	typeText(t, m, "b")
	require.That(t, len(queries) == 1 && !tb.comp.waiting, queries)
	mustContain(t, m, "ab.go")
	mustNotContain(t, m, "aa.go", "src/xb.go")
	typeText(t, m, "x") // an empty narrowing is answered locally too
	require.That(t, len(queries) == 1 && !tb.comp.visible(), queries, tb.comp)
	press(t, m, key(tea.KeyBackspace), key(tea.KeyBackspace))
	require.That(t, len(queries) == 1 && len(tb.comp.items) == 4, queries, tb.comp.items)
	typeText(t, m, "D") // case-insensitive; a directory matches without its slash
	require.That(t, len(queries) == 1 && len(tb.comp.items) == 1 && tb.comp.items[0].label == "ade/", tb.comp.items)

	// A pasted mention caches its own query; backspacing past it asks again.
	tb.editor.SetValue("x @ab")
	drain(t, m, m.updateCompletion(tb))
	require.That(t, len(queries) == 2 && queries[1] == "ab", queries)
	press(t, m, key(tea.KeyBackspace))
	require.That(t, len(queries) == 3 && queries[2] == "a", queries)
	typeText(t, m, "b")
	require.That(t, len(queries) == 3 && len(tb.comp.items) == 1, queries, tb.comp.items)

	// A full page may be truncated: narrowing it still asks.
	tb.editor.SetValue("@big")
	drain(t, m, m.updateCompletion(tb))
	typeText(t, m, "g")
	require.That(t, len(queries) == 5 && queries[4] == "bigg", queries)
}

func TestFileCompletionFuzzy(t *testing.T) {
	m, d := modelFixture(t)
	var queries []proto.FSFilesParams
	files := []string{"internal/gitignore.go", ".gitignore", "go.mod", "src/gitn/", "tig"}
	onFiles(t, d, func(p proto.FSFilesParams) proto.FSFilesResult {
		queries = append(queries, p)
		return proto.FSFilesResult{Files: filematch.Rank(files, p.Query), Fuzzy: true}
	})
	tb := focusLive(t, m, d, "a")
	typeText(t, m, "@git")
	require.That(t, len(queries) == 1 && queries[0].Fuzzy, queries)
	labels := func() (out []string) {
		for _, it := range tb.comp.items {
			out = append(out, it.label)
		}
		return out
	}
	// Name prefixes (shorter first) before a name containing it.
	require.That(t, slices.Equal(labels(), []string{"src/gitn/", "internal/gitignore.go", ".gitignore"}), labels())
	typeText(t, m, "n") // a subsequence, narrowed and re-ranked locally
	require.That(t, len(queries) == 1 && !tb.comp.waiting, queries)
	// An exact name, then equal spans by shorter path: .gitignore moves up.
	require.That(t, slices.Equal(labels(), []string{"src/gitn/", ".gitignore", "internal/gitignore.go"}), labels())
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "@.gitignore ", tb.editor.Value())
}

func TestFileCompletionCacheFollowsScope(t *testing.T) {
	m, d := modelFixture(t)
	var queries []proto.FSFilesParams
	onFiles(t, d, func(p proto.FSFilesParams) proto.FSFilesResult {
		queries = append(queries, p)
		return proto.FSFilesResult{Files: []string{p.Cwd + "/ab.go"}}
	})
	drain(t, m, m.newDraft())
	drain(t, m, m.ensureHeaderGit())
	tb := m.cur
	tb.cwd = "/one"
	typeText(t, m, "@")
	require.That(t, len(queries) == 1 && queries[0].Cwd == "/one", queries)

	// Another directory: the cached answer is not narrowed, it asks there.
	tb.cwd = "/two"
	typeText(t, m, "a")
	require.That(t, len(queries) == 2 && queries[1].Cwd == "/two" && queries[1].Query == "a", queries)
	mustContain(t, m, "/two/ab.go")

	// An answer that arrives after the directory changed is dropped.
	m.popupVersion++
	tb.comp.version = m.popupVersion
	tb.comp.waiting = true
	tb.cwd = "/three"
	m.receive(client.Message{Tag: request{method: proto.MethodFSFiles, tab: tb.id, version: tb.comp.version}, Frame: proto.Frame{Result: raw(proto.FSFilesResult{Files: []string{"/two/old.go"}})}})
	require.That(t, !tb.comp.visible(), tb.comp)
	mustNotContain(t, m, "/two/old.go")
	require.That(t, m.queryFiles(fileQuery{gen: m.generation, tab: tb.id, cwd: "/two", version: tb.comp.version, query: "a"}) == nil, "old cwd queried")
	typeText(t, m, "b")
	require.That(t, len(queries) == 3 && queries[2].Cwd == "/three", queries)

	// Esc ends the mention: typing it again asks instead of reusing.
	press(t, m, key(tea.KeyEscape))
	typeText(t, m, "c")
	require.That(t, len(queries) == 4 && queries[3].Query == "abc", queries)
}

func TestCompletionArrowKeysMoveSelection(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodFSFiles, func(proto.Frame) (any, *proto.Error) {
		return proto.FSFilesResult{Files: []string{"a.go", "b.go", "c.go"}}, nil
	})
	tb := focusLive(t, m, d, "a")
	typeText(t, m, "@")
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	require.That(t, tb.comp.index == 2, tb.comp.index)
	press(t, m, key(tea.KeyDown)) // wraps
	require.That(t, tb.comp.index == 0, tb.comp.index)
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "@c.go ", tb.editor.Value())

	tb.editor.SetValue("")
	typeText(t, m, "/")
	first := tb.comp.items[0].insert
	press(t, m, key(tea.KeyDown))
	require.That(t, tb.comp.index == 1, tb.comp.index)
	press(t, m, key(tea.KeyUp), key(tea.KeyUp))
	require.That(t, tb.comp.index == len(tb.comp.items)-1, tb.comp.index)
	press(t, m, key(tea.KeyDown), key(tea.KeyTab))
	require.That(t, tb.editor.Value() == first, tb.editor.Value())
}

func TestCompletionAfterDraftRestore(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	typeText(t, m, "/mo")
	require.That(t, tb.comp.visible())
	tb.restoreInput("unsent", nil, false)
	m.acceptCompletion(tb)
	require.That(t, !tb.comp.visible() && tb.editor.Value() == "unsent", tb.editor.Value())
}

func TestFileCompletionClearedOnReconnect(t *testing.T) {
	for _, state := range []string{"waiting", "ready"} {
		t.Run(state, func(t *testing.T) {
			m, d := modelFixture(t)
			tb := focusLive(t, m, d, "a")
			d.on(proto.MethodFSFiles, func(proto.Frame) (any, *proto.Error) {
				return proto.FSFilesResult{Files: []string{"old.go"}}, nil
			})
			cmd := m.update(key('@'))
			if state == "ready" {
				drain(t, m, cmd)
				mustContain(t, m, "old.go")
			}
			require.That(t, tb.comp.visible() && tb.comp.waiting == (state == "waiting"), tb.comp)

			m.retry = 0
			retry := m.disconnected()
			drain(t, m, m.update(retry()))
			require.Thatf(t, !tb.comp.visible(), "stale completion after reconnect: %+v", tb.comp)
			press(t, m, key(tea.KeyTab))
			require.That(t, tb.editor.Value() == "@", "old path inserted", tb.editor.Value())
		})
	}
}

func TestCompletionReconnectDuringCommandLoad(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusCommands(t, m, d, "a")
	tb.commandsLoaded = false
	require.That(t, m.loadCommands(tb) != nil && tb.commandsLoading)
	// The old command's reply is lost when the connection drops.
	d.on(proto.MethodSessionCommands, func(proto.Frame) (any, *proto.Error) {
		return proto.CommandsResult{Commands: []proto.Command{{Name: "reconnected"}}}, nil
	})
	m.retry = 0
	retry := m.disconnected()
	drain(t, m, m.update(retry()))
	typeText(t, m, "/recon")
	require.That(t, tb.commandsLoaded && !tb.commandsLoading, "same-epoch reconnect suppressed commands")
	mustContain(t, m, "/reconnected")
}

func TestCompletionAtSlashStart(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	for _, text := range []string{"/", "/help", "/帮助 arg"} {
		tb.editor.SetValue(text)
		m.updateCompletion(tb)
		press(t, m, key(tea.KeyHome))
		require.That(t, tb.editor.CursorOffset() == 0 && !tb.comp.visible() && tb.editor.Value() == text)
		press(t, m, key(tea.KeyRight))
		require.That(t, tb.comp.visible() && tb.comp.query == "")
		press(t, m, key(tea.KeyLeft))
		require.That(t, !tb.comp.visible())
	}
}

func TestEditorWheelMovesPastCompletion(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusCommands(t, m, d, "a")
	const draft = "/rel extra"
	tb.editor.SetValue(draft)
	tb.editor.CompleteRange(len("/rel"), len("/rel"), "", 0)
	m.updateCompletion(tb)
	screen(m)
	require.That(t, tb.comp.visible() && tb.comp.items[0].label == "/reload")
	m.update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: m.lay.mainX + 3, Y: m.lay.editorTop + 1})
	require.That(t, tb.editor.CursorOffset() == len(draft))
	press(t, m, key(tea.KeyTab))
	require.That(t, !tb.comp.visible() && tb.editor.Value() == draft, tb.editor.Value())
	noQueuedRequest(t, d)
}

func TestFileCompletionNeverAcceptsPreviousPageWhileWaiting(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.editor.SetValue("@a")
	m.updateCompletion(tb)
	files := make([]string, fileLimit)
	files[0] = "alpha.go"
	r := request{method: proto.MethodFSFiles, tab: tb.id, session: "a", version: tb.comp.version}
	m.filesReady(r, proto.FSFilesResult{Files: files, Fuzzy: true})
	require.That(t, len(tb.comp.items) == fileLimit)
	m.update(key('z')) // leave the replacement request in debounce
	require.That(t, tb.comp.waiting && len(tb.comp.items) == 0, "old page remained selectable")
	m.acceptCompletion(tb) // mouse over the loading row
	press(t, m, key(tea.KeyTab), key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "@az" && !m.sideFocus && !tb.sending, "pending completion modified or submitted the draft")
	noRequest(t, d)
	r.version = tb.comp.version
	m.failed(r, tb, &proto.Error{Code: proto.CodeBusy})
	require.That(t, !tb.comp.visible() && tb.editor.Value() == "@az")
}

func TestFileCompletionIsBoundToDraftDirectory(t *testing.T) {
	m, _ := modelFixture(t)
	drain(t, m, m.newDraft())
	tb := m.cur
	tb.editor.SetValue("@a")
	m.updateCompletion(tb)
	m.filesReady(request{tab: tb.id, version: tb.comp.version}, proto.FSFilesResult{Files: []string{"alpha.go"}})
	require.That(t, tb.comp.visible())
	m.setDraftCwd("/another")
	m.acceptCompletion(tb)
	require.That(t, tb.editor.Value() == "@a" && !tb.comp.visible(), "old project's candidate was accepted")

	tb.logicalID = "opening-codex"
	tb.opening = true
	require.That(t, m.updateCompletion(tb) == nil && !tb.comp.visible(), "searched a saved session as a draft")
}

func TestCompletionHandoffAndNoArgBuiltins(t *testing.T) {
	// 1. Disabled /handoff must not be replaced by a fuzzy-matching command on Enter.
	m, d := modelFixture(t)
	tb := focusCommands(t, m, d, "a")
	tb.commands = []proto.Command{{Name: "handoff-extra", Description: "other"}}
	tb.commandsLoaded = true
	typeText(t, m, "/handoff")
	require.That(t, tb.comp.visible() && tb.comp.items[0].label == "/handoff-extra", tb.comp.items)
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.Thatf(t, tb.editor.Value() == "/handoff", "disabled /handoff was replaced by fuzzy match: %q", tb.editor.Value())

	// 2. /handoff with trailing arguments and caret on the command preserves the draft.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Actions.Handoff = true })
	tb.editor.SetValue("/handoff extra")
	tb.editor.CompleteRange(len("/handoff"), len("/handoff"), "", 0)
	m.updateCompletion(tb)
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.Thatf(t, tb.editor.Value() == "/handoff extra", "trailing args wiped on /handoff: %q", tb.editor.Value())

	// 3. Partial no-arg builtin before trailing args completes without wiping args or executing.
	tb.editor.SetValue("/rel extra")
	tb.editor.CompleteRange(len("/rel"), len("/rel"), "", 0)
	m.updateCompletion(tb)
	require.That(t, tb.comp.visible() && tb.comp.items[0].label == "/reload", tb.comp.items)
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.Thatf(t, tb.editor.Value() == "/reload  extra", "no-arg builtin completion wiped trailing args: %q", tb.editor.Value())

	// 4. Exact no-arg builtin before trailing args passes to slash (warns, does not run /reload).
	tb.editor.SetValue("/reload extra")
	tb.editor.CompleteRange(len("/reload"), len("/reload"), "", 0)
	m.updateCompletion(tb)
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.Thatf(t, strings.Contains(m.toast.text, "/reload"), "expected /reload usage warning, got %q", m.toast.text)
}
