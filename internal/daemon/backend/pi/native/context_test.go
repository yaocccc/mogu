package native

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver/contextdata"
	"github.com/yaocccc/mogu/internal/require"
)

func prompt(id, body string) Entry {
	return Entry{ID: id, Type: "message", Role: "system", Message: json.RawMessage(body)}
}

func replay(path []Entry) *contextdata.ContextBreakdown {
	got, _ := ReplayPrefix(path)
	return got
}

func TestSystemReplay(t *testing.T) {
	t.Parallel()
	const latest = `{"name":"lookup","description":"Search the catalog","parameters":{"private_schema":true}}`
	got := replay([]Entry{
		prompt("a", `{"role":"system","content":"1234","sections":{"preamble":"xxxx","project_context":"obsolete","skills":"obsolete","cwd":"/private","private_section":"delete me"},"toolsAdded":[{"name":"lookup","description":"obsolete"},{"name":"gone"},{"name":"again","description":"obsolete"}]}`),
		prompt("b", `{"role":"system","content":"56","sections":{"project_context":"12345","skills":null,"tools":"xxxx","private_section":null},"toolsRemoved":[{"name":"gone"},{"name":"again"}],"toolsAdded":[`+latest+`,{"name":"again","description":"New"}]}`),
		prompt("c", `{"role":"system","sections":{"skills":"😀😀x","cwd":null}}`),
	})
	require.Thatf(t, got != nil && !got.Partial && len(got.Tools) == 2 && got.Tools[0].Description == "New" && got.Tools[1].Name == "lookup" && got.Tools[1].Description == "Search the catalog" && got.Tools[1].Tokens == (len(latest)+3)/4, "incorrect active declarations: %+v", got)
	want := map[string]int{"system": 4, "instructions": 2, "skills": 2, "tools": got.Tools[0].Tokens + got.Tools[1].Tokens}
	require.Thatf(t, maps.Equal(got.Categories, want), "categories: %v, want %v", got.Categories, want)
	b, _ := json.Marshal(got)
	for _, hidden := range []string{"private", "obsolete", "gone", "12345", "😀", "parameters"} {
		require.That(t, !strings.Contains(string(b), hidden), "non-public declaration or prompt data disclosed")
	}
}

func TestCheckpointAndEdits(t *testing.T) {
	t.Parallel()
	old := prompt("old", `{"role":"system","toolsAdded":[{"name":"stale"}]}`)
	checkpoint := Entry{Type: "compaction", ID: "c", Summary: "summary", Fields: Fields{
		FirstKeptEntryID: json.RawMessage(`"keep"`),
		SystemMessage:    json.RawMessage(`{"role":"system","content":"base","toolsAdded":[{"name":"active","description":"Current"}]}`),
	}}
	edit := func(target, replacement string) Entry {
		return Entry{Type: "context_edit", Fields: Fields{TargetID: json.RawMessage(`"` + target + `"`), Replacement: json.RawMessage(replacement)}}
	}
	user := Entry{Type: "message", ID: "keep", Role: "user", Counts: Counts{body: 80}}
	path := []Entry{
		{Type: "message", ID: "prefix", Role: "assistant", Counts: Counts{calls: 99}},
		user, old, {Type: "compaction", ID: "prev", Summary: "old summary", Fields: Fields{SystemMessage: old.Message}},
		{Type: "message", ID: "result", Role: "toolResult", Counts: Counts{body: 80}},
		edit("keep", "null"), checkpoint, edit("keep", `{"content":"12345"}`), edit("result", "null"),
		{Type: "custom_message", ID: "ext", Fields: Fields{Content: json.RawMessage(`"wrong content"`)}},
		edit("ext", `{"content":[{"type":"text","text":"ok"}]}`),
		prompt("new", `{"role":"system","sections":{"skills":"abcd"}}`),
	}
	got := replay(path)
	want := map[string]int{"user": 2, "compacted": 2, "extensions": 1, "system": 1, "skills": 1, "tools": tokens(len(`{"name":"active","description":"Current"}`))}
	require.Thatf(t, got != nil && !got.Partial && len(got.Tools) == 1 && got.Tools[0].Name == "active" && maps.Equal(got.Categories, want), "wrong projection: %+v", got)
	checkpoint.FirstKeptEntryID = json.RawMessage(`"c"`)
	got = replay([]Entry{old, user, checkpoint})
	require.Thatf(t, got != nil && !got.Partial && got.Categories["user"] == 0, "retain-none: %+v", got)
	checkpoint.SystemMessage = nil
	require.That(t, replay([]Entry{old, checkpoint}) == nil, "legacy compaction revived old declarations")
	got = replay([]Entry{old, user, edit("keep", `{"content":"ok"}`), edit("keep", `{"content":42}`)})
	require.Thatf(t, got != nil && got.Partial && got.Categories["user"] == 1, "invalid edit replaced last valid content: %+v", got)
}

func TestEditedAssistantAndExcludedBash(t *testing.T) {
	t.Parallel()
	got := replay([]Entry{
		prompt("s", `{"role":"system","content":"test"}`),
		{Type: "message", ID: "a", Role: "assistant", Counts: Counts{thinking: 16, calls: 24}},
		{Type: "context_edit", ID: "edit", Fields: Fields{TargetID: json.RawMessage(`"a"`), Replacement: json.RawMessage(`{"content":"done"}`)}},
		{Type: "message", ID: "b", Role: "bashExecution", Message: json.RawMessage(`{"command":"cmd","output":"1"}`)},
		{Type: "message", ID: "x", Role: "bashExecution", Message: json.RawMessage(`{"command":"other","output":"hidden","excludeFromContext":true}`)},
		{Type: "branch_summary", ID: "summary", Summary: "1234"},
	})
	want := map[string]int{"system": 1, "assistant": 1, "other": 1, "compacted": 1}
	require.Thatf(t, got != nil && !got.Partial && maps.Equal(got.Categories, want), "unexpected message counts: %+v", got)
}

func TestPublicTools(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"key=abc", "Authorization: Bearer abc", "token: abc", "sk-123456789", "ghp_12345678", "https://example.org", "www.example.com", "go /tmp/file", `C:\Users\home`, "a\u2028b", "a\vb", "a\u0085b", "\x1b[31mred", "\u202eformat", strings.Repeat("文", 300) + "password=abc",
		"see private/path", "run ./foo", "in '../x'", "'/'etc", "'src/**/*.go'", "**/*.go/x", "read/write/x", "Read\n/tmp/file", "a\tpassword=x", "file:///etc", "//host",
		"Connect to 10.23.45.67:8443", "host 10.0.0.1", "api.example.com:443", "localhost:3000", "[2001:db8::1]:443", "via fe80::1 only", "bind ::1", "2001:db8:0:0:0:0:0:1",
		"user@example", "use ghp_12345678", "token\u00a0=example", "key\u3000:\u00a0abc", "a\u00a0\vb", "(sk-123456789)", "d41d8cd98f00b204e9800998ecf8427e", "id: abcd-0123456789abcdef0123456789-xyz"} {
		if description(s) != "" {
			t.Errorf("unsafe description accepted: %q", s)
		}
	}
	// Pi's built-in read and ls descriptions, plus multi-line descriptions.
	for s, want := range map[string]string{
		"Read the contents of a file. Supports text files and images (jpg, png, gif, webp, bmp). Images are sent as attachments. For text files, output is truncated to 2000 lines or 50KB (whichever is hit first). Use offset/limit for large files. When you need the full file, continue with offset until complete.": "",
		"List directory contents. Returns entries sorted alphabetically, with '/' suffix for directories. Includes dotfiles. Output is truncated to 500 entries or 50KB (whichever is hit first).":                                                                                                                        "",
		"Find files.\r\n\tMatches '**/*.go', \"/\" or read/write.\n": "Find files. Matches '**/*.go', \"/\" or read/write.",
		"Execute a bash command in the current working directory. Returns stdout and stderr. Output is truncated to last 2000 lines or 50KB (whichever is hit first). If truncated, full output is saved to a temp file. Optionally provide a timeout in seconds.": "",
		"Never logs tokens. Requires v1.2.3, 1.2.3 or v1.2.3.4; supports gpt-4.1, qwen2.5:7b and ask-question; see std::fs, 16:9 and 10:30.":                                                                                                                       "",
		"Use\u00a0this\u2003tool.": "Use this tool.",
		"Calls mcp__github__create_pull_request_review on Qwen3-Coder-480B-A35B-Instruct-FP8.": "",
	} {
		if want == "" {
			want = s
		}
		if got := description(s); got != want {
			t.Errorf("description(%q) = %q", s, got)
		}
	}
	d := description(strings.Repeat("文", 300))
	require.That(t, len(d) <= 512 && len(d) >= 500 && utf8.ValidString(d), "description not bounded on a UTF-8 boundary")
	var tools []string
	for i := range 67 {
		tools = append(tools, fmt.Sprintf(`{"name":"tool%02d"}`, i))
	}
	tools = append(tools, `{"name":"/tmp/bad"}`, `{"name":"ghp_12345678"}`, `{"name":"sk-123456789"}`, `{"name":"www.example.com"}`, `{"name":"10.0.0.1"}`, `{"name":"mcp__ghp_12345678"}`, `{"name":"mcp__srv__sk-123456789"}`)
	got := replay([]Entry{
		prompt("a", `{"role":"system","toolsAdded":[`+strings.Join(tools, ",")+`]}`),
		prompt("b", `{"role":"system","toolsRemoved":[{"name":"tool00"}],"toolsAdded":[{"name":"tool01","description":"password=hidden"}]}`),
	})
	require.That(t, got != nil && got.Partial && len(got.Tools) == 64 && got.Tools[0].Name == "tool01" && got.Tools[0].Description == "" && got.Tools[63].Name == "tool64", "list was truncated before replay or exposed unsafe data")
	b, _ := json.Marshal(got)
	for _, hidden := range []string{"ghp_", "sk-", "example", "10.0.0.1", "hidden"} {
		require.Thatf(t, !strings.Contains(string(b), hidden), "filtered name disclosed: %s", hidden)
	}
	names := []string{"Qwen3-Coder-480B-A35B-Instruct-FP8", "ask-question", "mcp__github__create_pull_request_review", "mcp__ghost__search_skills", "mcp__ask__sk-ip", "v1.2.3"}
	var decls []string
	for _, n := range names {
		decls = append(decls, `{"name":"`+n+`"}`)
	}
	got = replay([]Entry{prompt("a", `{"role":"system","toolsAdded":[`+strings.Join(decls, ",")+`]}`)})
	require.Thatf(t, got != nil && !got.Partial && len(got.Tools) == len(names), "common tool names hidden: %+v", got)
}

func TestOversizedSystemPatch(t *testing.T) {
	t.Parallel()
	base := prompt("a", `{"role":"system","content":"x","toolsAdded":[{"name":"stale","description":"Old"}]}`)
	repeat := func(item string, n int) string { return strings.TrimSuffix(strings.Repeat(item+",", n), ",") }
	for name, body := range map[string]string{
		"keys":     `{"role":"system",` + repeat(`"toolsAdded":null`, 9000) + `}`,
		"sections": `{"role":"system","sections":{` + repeat(`"s":null`, 9000) + `}}`,
		"removed":  `{"role":"system","toolsRemoved":[` + repeat(`{"name":"stale"}`, 9000) + `]}`,
		"added":    `{"role":"system","toolsAdded":[` + repeat(`{"name":"x"}`, 9000) + `]}`,
		"invalid":  `{"role":"system","toolsRemoved":[{}]}`,
		"trailing": `{"role":"system"} {}`,
	} {
		if got := replay([]Entry{base, prompt("b", body)}); got != nil {
			t.Errorf("%s: oversized or malformed patch reused stale declarations: %+v", name, got)
		}
	}
	// A single large schema is counted but never disclosed.
	schema := `{"name":"big","description":"Big tool","parameters":{"private_schema":"` + strings.Repeat("p", 1<<20) + `"}}`
	got := replay([]Entry{base, prompt("b", `{"role":"system","toolsAdded":[`+schema+`]}`)})
	require.Thatf(t, got != nil && !got.Partial && len(got.Tools) == 2 && got.Tools[0].Name == "big" && got.Tools[0].Tokens == tokens(len(schema)), "large schema: %+v", got)
	b, _ := json.Marshal(got)
	require.That(t, !strings.Contains(string(b), "private_schema") && len(b) <= 4096, "schema disclosed")
}
