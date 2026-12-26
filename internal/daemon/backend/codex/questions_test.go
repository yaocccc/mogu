//go:build unix

package codex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestQuestionScope(t *testing.T) {
	t.Parallel()
	p := params{ThreadID: "thread", TurnID: "turn", ItemID: "item", Cwd: "/work", Command: "ls -l"}
	q, e := ask("item/commandExecution/requestApproval", p, "")
	require.That(t, e == nil && q.message == "/work\nls -l" && q.method == "confirm", q, e)
	p.Kind = json.RawMessage(`"writeStdin"`)
	_, e = ask("item/commandExecution/requestApproval", p, "")
	require.That(t, e != nil, "presented terminal input as a command")
	p.Kind = nil
	p.Command = "echo\x1b[2Jhidden"
	_, e = ask("item/commandExecution/requestApproval", p, "")
	require.That(t, e != nil, "invisible command")
	p.Permissions = json.RawMessage(`{"network":{"enabled":true},"fileSystem":{"read":["/work/notes"]}}`)
	q, e = ask("item/permissions/requestApproval", p, "")
	require.That(t, e == nil && strings.Contains(q.message, "Network access") && strings.Contains(q.message, "Read: /work/notes"), q, e)
	p.Permissions = json.RawMessage(`{"network":{"enabled":true},"futureGrant":true}`)
	_, e = ask("item/permissions/requestApproval", p, "")
	require.That(t, e != nil, "allowed unrepresentable grant")
	_, e = ask("item/fileChange/requestApproval", p, "")
	require.That(t, e != nil, "approved unknown paths")
	p.GrantRoot = "/work"
	_, e = ask("item/fileChange/requestApproval", p, "add: /work/file")
	require.That(t, e != nil, "offered a session-wide grant as a single file decision")
	p.Permissions = json.RawMessage(`{"fileSystem":{"entries":[{"path":{"type":"glob_pattern","pattern":"**"},"access":"write"}]}}`)
	_, e = ask("item/permissions/requestApproval", p, "")
	require.That(t, e != nil, "offered unrepresentable permission pattern")
}

// Codex 0.177 marks local requests and lists the decisions a client may send.
func TestLocalCommandDecisions(t *testing.T) {
	t.Parallel()
	base := params{ThreadID: "thread", TurnID: "turn", ItemID: "item", Cwd: "/work", Command: "ls", EnvironmentID: "local"}
	for raw, deny := range map[string]string{
		``:     "decline",
		`null`: "decline",
		`["accept",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["echo","hello"]}},"cancel"]`: "cancel",
		`["accept","acceptForSession","decline","cancel"]`:                                                "decline",
	} {
		p := base
		p.AvailableDecisions = json.RawMessage(raw)
		q, e := ask("item/commandExecution/requestApproval", p, "")
		require.That(t, e == nil && q.deny == deny, raw, q, e)
		if !strings.Contains(raw, "acceptForSession") {
			require.That(t, q.method == "confirm" && len(q.options) == 0, raw, q)
		}
	}
	for _, raw := range []string{`["acceptForSession","decline"]`, `["accept","acceptForSession"]`, `["accept"]`, `[]`, `{}`, `["accept","decline",7]`} {
		p := base
		p.AvailableDecisions = json.RawMessage(raw)
		_, e := ask("item/commandExecution/requestApproval", p, "")
		require.That(t, e != nil, "offered decisions without a single accept and safe denial", raw)
	}
	p := base
	p.Permissions = json.RawMessage(`{"network":{"enabled":true}}`)
	_, e := ask("item/permissions/requestApproval", p, "")
	require.That(t, e == nil, "local permissions rejected", e)
	p.EnvironmentID = "remote"
	for _, m := range []string{"item/commandExecution/requestApproval", "item/permissions/requestApproval"} {
		_, e := ask(m, p, "")
		require.That(t, e != nil, "remote environment accepted", m)
	}
	var fresh params
	require.That(t, decodeRequest("item/commandExecution/requestApproval", json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"i","availableDecisions":["accept","cancel"]}`), &fresh) && string(fresh.AvailableDecisions) == `["accept","cancel"]`, fresh)
	require.That(t, !decodeRequest("item/permissions/requestApproval", json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"i","availableDecisions":["accept"]}`), &fresh), "decisions accepted outside commands")
}

func TestManagedNetworkApprovalScope(t *testing.T) {
	t.Parallel()
	const method = "item/commandExecution/requestApproval"
	const envelope = `{"threadId":"t","turnId":"u","itemId":"i","kind":"command","availableDecisions":["accept","acceptForSession","cancel"],"networkApprovalContext":{"host":"example.org","protocol":"https"}}`
	offered := func(raw string) bool {
		var p params
		if !decodeRequest(method, json.RawMessage(raw), &p) {
			return false
		}
		_, err := ask(method, p, "")
		return err == nil
	}
	require.That(t, offered(envelope) && offered(`{"command":null,"cwd":null,`+envelope[1:]), "native host approval refused")
	for _, host := range []string{"", "bad host", "example.org@elsewhere.org", "example.org:443", "*.org", ".org", "example..org",
		"example.org/path", "ex\u0430mple.org", "xn--exmple-4nf.org", "example.org\u202e", "127.1", "0x7f000001", "fe80::1%eth0"} {
		require.That(t, !offered(strings.Replace(envelope, "example.org", host, 1)), "ambiguous host offered", host)
	}
	for _, field := range []string{`"command":"ls"`, `"cwd":"/work"`, `"commandActions":[]`, `"environmentId":"remote"`, `"additionalPermissions":{}`} {
		require.That(t, !offered("{"+field+","+envelope[1:]), "mixed network scope", field)
	}
	for from, to := range map[string]string{
		`"https"`: `"ftp"`, `"host":`: `"future":true,"host":`, `"protocol":`: `"protocol":"http","protocol":`,
		`"command"`: `"writeStdin"`, `"availableDecisions":["accept","acceptForSession","cancel"],`: "",
		`["accept","acceptForSession","cancel"]`: "null", `"accept","acceptForSession",`: "", `,"cancel"`: "",
	} {
		require.That(t, !offered(strings.Replace(envelope, from, to, 1)), "unsupported scope", from, to)
	}
	// Without a native session grant, an explicit accept + denial is one-time.
	once := strings.Replace(envelope, `"acceptForSession",`, "", 1)
	var p params
	require.That(t, decodeRequest(method, json.RawMessage(once), &p), once)
	q, err := ask(method, p, "")
	require.That(t, err == nil && q.method == "confirm" && len(q.options) == 0 && q.deny == "cancel" && q.canApproveOnce() && strings.Contains(q.message, "example.org"), q, err)
}

// Path components are checked separately so deep directories are not one long token.
func TestDeepPathVisible(t *testing.T) {
	t.Parallel()
	deep := "/home/developer/workspace/sample-project"
	p := params{ThreadID: "thread", TurnID: "turn", ItemID: "item", Cwd: deep, Command: "ls"}
	q, e := ask("item/commandExecution/requestApproval", p, "")
	require.That(t, e == nil && strings.HasPrefix(q.message, deep+"\n"), q, e)
	change := fileChange{Path: deep + "/a"}
	change.Kind.Type = "add"
	require.That(t, fileSummary([]fileChange{change}, deep) == "add: "+change.Path, "deep file path rejected")
	for _, bad := range []string{"/work/" + strings.Repeat("a", 32), "/work/secret", "/work/a\x1b"} {
		p.Cwd = bad
		_, e := ask("item/commandExecution/requestApproval", p, "")
		require.That(t, e != nil, "sensitive path accepted", bad)
	}
	p.Cwd, p.Command = "/work", "cat "+deep
	_, e = ask("item/commandExecution/requestApproval", p, "")
	require.That(t, e != nil, "command text detection relaxed")
}

// Never advertise or grant unrepresentable scopes. Exercise the complete
// transport/turn path including a server blocked on an answer BEFORE the ACK.
func TestUnrepresentedRequestFailsClosed(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"command", "file", "permissions", "input"} {
		t.Run(kind, func(t *testing.T) {
			r, b := openConfigured(t, `{"requests":["`+kind+`"],"approvalBeforeAck":true,"unsupportedRequest":true}`)
			rec, e := b.Send(t.Context(), input("test"))
			require.That(t, e == nil && rec.State == driver.Accepted, rec, e)
			ev := waitKind(t, b, driver.TurnEnded)
			require.That(t, ev.Outcome == driver.TurnInterrupted && r.count(t, kind+"-denied") == 1 && r.count(t, kind+"-accepted") == 0 && r.count(t, "turn/start") == 1, "unrepresented action was not rejected", ev)
		})
	}
}
