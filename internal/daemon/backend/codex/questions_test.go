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
	p := params{ThreadID: "thread", TurnID: "turn", ItemID: "item", Cwd: "/work", Command: "ls -l"}
	q, e := ask("item/commandExecution/requestApproval", p, "")
	require.That(t, e == nil && q.message == "/work\nls -l" && q.method == "confirm", q, e)
	p.Kind = json.RawMessage(`"writeStdin"`)
	if _, e = ask("item/commandExecution/requestApproval", p, ""); e == nil {
		t.Fatal("presented terminal input as a command")
	}
	p.Kind = nil
	p.Command = "echo\x1b[2Jhidden"
	if _, e = ask("item/commandExecution/requestApproval", p, ""); e == nil {
		t.Fatal("invisible command")
	}
	p.Permissions = json.RawMessage(`{"network":{"enabled":true},"fileSystem":{"read":["/work/notes"]}}`)
	q, e = ask("item/permissions/requestApproval", p, "")
	require.That(t, e == nil && strings.Contains(q.message, "Network access") && strings.Contains(q.message, "Read: /work/notes"), q, e)
	p.Permissions = json.RawMessage(`{"network":{"enabled":true},"futureGrant":true}`)
	if _, e = ask("item/permissions/requestApproval", p, ""); e == nil {
		t.Fatal("allowed unrepresentable grant")
	}
	if _, e = ask("item/fileChange/requestApproval", p, ""); e == nil {
		t.Fatal("approved unknown paths")
	}
	p.GrantRoot = "/work"
	if _, e = ask("item/fileChange/requestApproval", p, "add: /work/file"); e == nil {
		t.Fatal("offered a session-wide grant as a single file decision")
	}
	p.Permissions = json.RawMessage(`{"fileSystem":{"entries":[{"path":{"type":"glob_pattern","pattern":"**"},"access":"write"}]}}`)
	if _, e = ask("item/permissions/requestApproval", p, ""); e == nil {
		t.Fatal("offered unrepresentable permission pattern")
	}
}

// Never advertise or grant unrepresentable scopes. Exercise the complete
// transport/turn path including a server blocked on an answer BEFORE the ACK.
func TestUnrepresentedRequestFailsClosed(t *testing.T) {
	for _, kind := range []string{"command", "file", "permissions", "input"} {
		t.Run(kind, func(t *testing.T) {
			r := setup(t)
			r.config(t, `{"requests":["`+kind+`"],"approvalBeforeAck":true,"unsupportedRequest":true}`)
			b := r.open(t, nil)
			rec, e := b.Send(t.Context(), input("test"))
			require.That(t, e == nil && rec.State == driver.Accepted, rec, e)
			ev := waitKind(t, b, driver.TurnEnded)
			if ev.Text != "interrupted" || r.count(t, kind+"-denied") != 1 || r.count(t, kind+"-accepted") != 0 || r.count(t, "turn/start") != 1 {
				t.Fatal("unrepresented action was not rejected", ev)
			}
		})
	}
}
