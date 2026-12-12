package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSlashCompletionAndDispatch(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionCommands, func(proto.Frame) (any, *proto.Error) {
		return proto.CommandsResult{Commands: []proto.Command{{Name: "review", Description: "Review code", Source: "prompt"}}}, nil
	})
	tb := focusLive(t, m, d, "a") // loads session.commands once live
	typeText(t, m, "/rev")
	mustContain(t, m, "/review", "[prompt] Review code")
	typeText(t, m, "x")
	require.That(t, !tb.comp.visible(), "no match should hide completion")
	press(t, m, key(tea.KeyBackspace), key(tea.KeyBackspace), key(tea.KeyBackspace), key(tea.KeyBackspace))
	typeText(t, m, "mo")
	mustContain(t, m, "/model")
	press(t, m, key(tea.KeyTab))
	if tb.editor.Value() != "/model " {
		t.Fatalf("%q", tb.editor.Value())
	}
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionModels, nil)
	require.That(t, tb.footer.pinned, "/model did not open the model panel")
	press(t, m, key(tea.KeyEscape)) // the panel takes Enter while open
	// Unknown slash text goes to Pi verbatim.
	typeText(t, m, "/review src please")
	press(t, m, key(tea.KeyEnter))
	var p proto.PromptParams
	expect(t, d, proto.MethodSessionPrompt, &p)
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
	if v1 == v2 || tb.comp.kind != '@' || tb.comp.query != "mai" {
		t.Fatal(tb.comp)
	}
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
	if tb.editor.Value() != "see @src/main.go " {
		t.Fatalf("%q", tb.editor.Value())
	}
}

func TestDraftFileCompletionQueriesCwd(t *testing.T) {
	m, d := modelFixture(t)
	drain(t, m, m.newDraft())
	syncDashboard(t, m)
	tb := m.cur
	tb.cwd = "/work/proj"
	for _, r := range "see @ma" {
		m.update(key(r))
	}
	if tb.session != "" || tb.comp.kind != '@' {
		t.Fatal(tb.session, tb.comp)
	}
	drain(t, m, m.queryFiles(fileQuery{gen: m.generation, tab: tb.id, cwd: tb.cwd, version: tb.comp.version, query: "ma"}))
	var q proto.FSFilesParams
	expect(t, d, proto.MethodFSFiles, &q)
	require.That(t, q.Session == "" && q.Cwd == "/work/proj" && q.Query == "ma", q)
	noRequest(t, d) // no session.new just for completion
	m.receive(client.Message{Tag: request{method: proto.MethodFSFiles, tab: tb.id, version: tb.comp.version}, Frame: proto.Frame{Result: raw(proto.FSFilesResult{Files: []string{"main.go"}})}})
	press(t, m, key(tea.KeyTab))
	if tb.editor.Value() != "see @main.go " {
		t.Fatalf("%q", tb.editor.Value())
	}
}
