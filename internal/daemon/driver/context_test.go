package driver

import "testing"

func TestPrivateTextNamespacedPrefix(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"mcp__ghp_12345678", "mcp__srv__sk-123456789", "mcp__github_pat_abcdef", "x__AKIA123456", "ghp_12345678", "a\u00a0\x00"} {
		if !PrivateText(s) {
			t.Errorf("PrivateText(%q) = false", s)
		}
	}
	for _, s := range []string{"mcp__github__create_pull_request_review", "mcp__ghost__search_skills", "mcp__ask__sk-ip", "mcp_ghp_tool", "Qwen3-Coder-480B-A35B-Instruct-FP8"} {
		if PrivateText(s) {
			t.Errorf("PrivateText(%q) = true", s)
		}
	}
}
