package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// Only persisted branch evidence is available here, not unpersisted
// navigation or whether an agent is still running.
func branchFileEvidence(path string) (string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	role, stop, _, _, err := TimedBranchEvidence(f)
	return role, stop, err
}

func TestNestedBranchEvidence(t *testing.T) {
	t.Parallel()
	const parent = `{"type":"session","id":"s"}
{"type":"message","id":"u","parentId":null,"timestamp":10,"message":{"role":"user"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","stopReason":"toolUse","timestamp":20}}
`
	const children = `{"type":"message","id":"cu","parentId":"a","timestamp":30,"message":{"role":"user"}}
{"type":"message","id":"ca","parentId":"cu","timestamp":40,"message":{"role":"assistant","stopReason":"stop"}}
`
	for name, owned := range map[string]string{
		"entry":   `"parentToolCallId":"p","message":{`,
		"message": `"message":{"parentToolCallId":"p",`,
	} {
		t.Run(name, func(t *testing.T) {
			branch := parent + strings.ReplaceAll(children, `"message":{`, owned)
			role, stop, terminal, user, err := TimedBranchEvidence(strings.NewReader(branch))
			require.That(t, err == nil && role == "assistant" && stop == "toolUse" && terminal == 20 && user == 10, role, stop, terminal, user, err)

			branch += `{"type":"message","id":"done","parentId":"ca","timestamp":50,"message":{"role":"assistant","stopReason":"stop"}}`
			role, stop, terminal, user, err = TimedBranchEvidence(strings.NewReader(branch))
			require.That(t, err == nil && role == "assistant" && stop == "stop" && terminal == 50 && user == 10, role, stop, terminal, user, err)
			_, _, _, _, err = TimedBranchEvidence(strings.NewReader(strings.Replace(branch, "null", `"ca"`, 1)))
			require.That(t, err != nil, "accepted cycle through nested messages")
		})
	}
}

func TestTimedBranchEvidence(t *testing.T) {
	t.Parallel()
	header := "{\"type\":\"session\",\"id\":\"s\"}\n"
	user := "{\"type\":\"message\",\"id\":\"u\",\"parentId\":null,\"message\":{\"role\":\"user\",\"content\":\"hi\"}}\n"
	assistant := func(reason string) string {
		return fmt.Sprintf("{\"type\":\"message\",\"id\":\"a\",\"parentId\":\"u\",\"message\":{\"role\":\"assistant\",\"stopReason\":%q,\"content\":[]}}\n", reason)
	}
	for _, tt := range []struct {
		name, data, role, stop string
		bad                    bool
	}{
		{"empty", "", "", "", true},
		{"header", header, "", "", false},
		{"user", header + user, "user", "", false},
		{"tool-use", header + user + assistant("toolUse"), "assistant", "toolUse", false},
		{"unknown", header + user + assistant(""), "assistant", "", false},
		{"stop", header + user + assistant("stop"), "assistant", "stop", false},
		{"length", header + user + assistant("length"), "assistant", "length", false},
		{"error", header + user + assistant("error"), "assistant", "error", false},
		{"abort", header + user + assistant("aborted"), "assistant", "aborted", false},
		{"tool-result", header + user + assistant("toolUse") + `{"type":"message","id":"r","parentId":"a","message":{"role":"toolResult","content":[]}}`, "toolResult", "", false},
		{"metadata", header + user + `{"type":"session_info","id":"meta","parentId":"u","name":"Named"}`, "user", "", false},
		{"partial-after-stop", header + user + assistant("stop") + `{"type":"message","id":"next`, "", "", true},
		{"branch", header + user + assistant("stop") + `{"type":"message","id":"branch","parentId":"u","message":{"role":"user","content":"branch"}}`, "user", "", false},
		{"unrelated-old-branch", header + user + assistant("toolUse") + `{"type":"message","id":"branch","parentId":"u","message":{"role":"assistant","content":[],"stopReason":"stop"}}`, "assistant", "stop", false},
		{"replaced-message", header + user + `{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","stopReason":"stop"},"message":{"role":"assistant"}}`, "assistant", "", false},
		{"cleared-message", header + user + `{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","stopReason":"stop"},"message":null}`, "", "", true},
		{"metadata-after-stop", header + user + assistant("stop") + `{"type":"session_info","id":"meta","parentId":"a","name":"Named"}`, "assistant", "stop", false},
		{"custom-message-after-user", header + user + `{"type":"message","id":"custom","parentId":"u","message":{"role":"custom","content":"notice"}}`, "custom", "", false},
		{"non-message-role", header + user + `{"type":"custom","id":"custom","parentId":"u","message":{"role":"assistant","stopReason":"stop"}}`, "user", "", false},
		{"missing-ancestor", header + assistant("stop"), "", "", true},
		{"duplicate-entry", header + user + assistant("stop") + assistant("stop"), "", "", true},
		{"cycle-before-stop", header + strings.Replace(user, "null", `"a"`, 1) + assistant("stop"), "", "", true},
		{"off-branch-cycle", header + user + `{"type":"custom","id":"x","parentId":"x"}` + "\n" + assistant("stop"), "assistant", "stop", false},
		{"malformed-earlier-record", header + "{bad}\n" + assistant("stop"), "", "", true},
		{"partial-with-newline", header + user + assistant("stop") + "{\"type\":\n", "", "", true},
		{"trailing-whitespace", header + user + assistant("stop") + " \n\t\n ", "assistant", "stop", false},
		{"complete-without-newline", header + user + strings.TrimSuffix(assistant("stop"), "\n"), "assistant", "stop", false},
		{"escaped-completion", header + user + `{"type":"message","id":"a","parentId":"u","message":{"role":"\u0061ssistant","stopReason":"\u0073top"}}`, "assistant", "stop", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := writeSessionFixture(t, t.TempDir(), "session", []byte(tt.data))
			role, stop, err := branchFileEvidence(path)
			require.Thatf(t, (err != nil) == tt.bad && !(!tt.bad && (role != tt.role || stop != tt.stop)), "got (%q,%q,%v), want (%q,%q,error=%v)", role, stop, err, tt.role, tt.stop, tt.bad)
		})
	}
	if _, _, err := branchFileEvidence(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing file treated as safe")
	}
}

func TestR5TimedTailNearestUserOnActiveBranch(t *testing.T) {
	t.Parallel()
	const branch = `{"type":"session","id":"session"}
{"type":"message","id":"first","message":{"role":"user","timestamp":10}}
{"type":"message","id":"other","parentId":"first","timestamp":30,"message":{"role":"user"}}
{"type":"message","id":"latest","parentId":"first","message":{"role":"user"}}
{"type":"message","id":"stop","parentId":"PARENT","timestamp":40,"message":{"role":"assistant","stopReason":"stop"}}
{"type":"session_info","id":"info","parentId":"stop"}`
	for parent, want := range map[string]int64{"first": 10, "latest": 0, "other": 30} {
		role, stop, terminal, user, err := TimedBranchEvidence(strings.NewReader(strings.Replace(branch, "PARENT", parent, 1)))
		require.That(t, err == nil && role == "assistant" && stop == "stop" && terminal == 40 && user == want, parent, role, stop, terminal, user, err)
	}
}
